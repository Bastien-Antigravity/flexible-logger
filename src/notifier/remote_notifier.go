package notifier

// =============================================================================
// ESSENTIAL PROCESS: Asynchronous Cap'n Proto notification dispatcher streaming alerts over SafeSocket TCP to notif-server. Failure policy: Drop-Newest + throttled warning on saturation; bounded drain timeout with fast abort on Close().
//
// DATA FLOW:
//   1. Queues NotifMessage instances into internal buffered channel.
//   2. Background worker serializes message using Cap'n Proto NotifierMsg schema.
//   3. Transmits binary frames over managed SafeSocket connection.
//
// KEY PARAMETERS:
//   - notifChan: Internal channel buffering alert messages.
//   - connectFn: Connection initializer returning managed io.WriteCloser.
//   - connReady: Synchronization channel signaling connection initialization.
// =============================================================================

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/error_handler"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"

	"github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/conn_manager"
	notifier_schema "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/schemas/notifier"

	capnp "capnproto.org/go/capnp/v3"
)

// -----------------------------------------------------------------------------

const (
	defaultNotifBufferSize = 1000
	defaultNotifDrainWait  = 2 * time.Second
	defaultNotifStopGrace  = 100 * time.Millisecond
	minNotifStopGrace      = 20 * time.Millisecond
)

// RemoteNotifier sends notifications to a remote NotifServer.
type RemoteNotifier struct {
	appName           string
	notifChan         chan *models.NotifMessage
	wg                sync.WaitGroup
	connectFn         func() io.WriteCloser
	conn              io.WriteCloser // stored reference for clean shutdown
	connMu            sync.Mutex     // guards conn reference
	connReady         chan struct{}  // signals that conn has been initialized
	closeOnce         sync.Once
	closeErr          error
	mu                sync.RWMutex
	drainTimeout      time.Duration
	closed            atomic.Bool
	aborted           atomic.Bool
	droppedCount      atomic.Uint64
	lastAlertNano     atomic.Int64
	lastAlertedDrops  atomic.Uint64
	dropAlertInterval atomic.Int64
	onDropAlert       func(droppedInWindow uint64, totalDropped uint64)
}

// -----------------------------------------------------------------------------

func newRemoteNotifierWithConn(appName string, bufferSize int, connectFn func() io.WriteCloser) *RemoteNotifier {
	if bufferSize <= 0 {
		bufferSize = defaultNotifBufferSize
	}
	rn := &RemoteNotifier{
		appName:      appName,
		notifChan:    make(chan *models.NotifMessage, bufferSize),
		connectFn:    connectFn,
		connReady:    make(chan struct{}),
		drainTimeout: defaultNotifDrainWait,
	}
	rn.dropAlertInterval.Store(int64(60 * time.Second))
	rn.wg.Add(1)
	go rn.worker()
	return rn
}

// -----------------------------------------------------------------------------

func NewRemoteNotifier(ip, port, publicIP *string, appName string) *RemoteNotifier {
	// We use the Performance Strategy for notifications as they should be non-blocking
	nm := conn_manager.NewPerformanceStrategy(nil)
	nm.OnError = func(attempt int, err error, source string, msg string) {
		error_handler.ReportTransientReconnectWarning("RemoteNotifier", source, err, 10*time.Second)
	}

	return newRemoteNotifierWithConn(appName, defaultNotifBufferSize, func() io.WriteCloser {
		return nm.Connect(ip, port, publicIP, "auto-hello:"+appName, conn_manager.ModeNonBlocking)
	})
}

// -----------------------------------------------------------------------------

// SetDrainTimeout overrides the maximum duration Close() waits for queued notifications to drain.
func (rn *RemoteNotifier) SetDrainTimeout(timeout time.Duration) {
	rn.mu.Lock()
	defer rn.mu.Unlock()
	rn.drainTimeout = timeout
}

// -----------------------------------------------------------------------------

// SetDropAlertInterval overrides the minimum duration between throttled queue-drop alerts (default 60s).
func (rn *RemoteNotifier) SetDropAlertInterval(interval time.Duration) {
	if interval < 0 {
		interval = 0
	}
	rn.dropAlertInterval.Store(int64(interval))
}

// -----------------------------------------------------------------------------

// SetOnDropAlert registers an optional callback invoked at most once per dropAlertInterval when notifications are dropped.
func (rn *RemoteNotifier) SetOnDropAlert(fn func(droppedInWindow uint64, totalDropped uint64)) {
	rn.mu.Lock()
	defer rn.mu.Unlock()
	rn.onDropAlert = fn
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) Notify(n *models.NotifMessage) error {
	rn.mu.RLock()
	if rn.closed.Load() {
		rn.mu.RUnlock()
		return ErrNotifierClosed
	}

	select {
	case rn.notifChan <- n:
		rn.mu.RUnlock()
		return nil
	default:
		rn.mu.RUnlock()
		total := rn.droppedCount.Add(1)
		rn.maybeTriggerDropAlert(total)
		return ErrNotifierBufferFull
	}
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) maybeTriggerDropAlert(totalDropped uint64) {
	interval := rn.dropAlertInterval.Load()
	now := time.Now().UnixNano()
	last := rn.lastAlertNano.Load()

	if last != 0 && interval > 0 && (now-last) < interval {
		return
	}
	if !rn.lastAlertNano.CompareAndSwap(last, now) {
		return
	}

	prevDrops := rn.lastAlertedDrops.Swap(totalDropped)
	droppedInWindow := totalDropped
	if totalDropped >= prevDrops {
		droppedInWindow = totalDropped - prevDrops
	}
	if droppedInWindow == 0 {
		droppedInWindow = 1
	}

	rn.mu.RLock()
	onDrop := rn.onDropAlert
	rn.mu.RUnlock()

	svc := rn.appName
	if svc == "" {
		svc = "RemoteNotifier"
	}
	errMsg := fmt.Errorf("%d remote notification(s) dropped in window (total dropped: %d)", droppedInWindow, totalDropped)
	error_handler.ReportTransientReconnectWarning(svc, "RemoteNotifier.BufferOverflow", errMsg, time.Duration(interval))

	if onDrop != nil {
		onDrop(droppedInWindow, totalDropped)
	}
}

// -----------------------------------------------------------------------------

// DroppedCount returns the total number of remote notifications dropped due to buffer saturation or shutdown abort.
func (rn *RemoteNotifier) DroppedCount() uint64 {
	return rn.droppedCount.Load()
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) closeActiveConn() {
	rn.connMu.Lock()
	if rn.conn != nil {
		_ = rn.conn.Close()
		rn.conn = nil
	}
	rn.connMu.Unlock()
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) Close() error {
	rn.closeOnce.Do(func() {
		rn.mu.Lock()
		rn.closed.Store(true)
		close(rn.notifChan)
		timeout := rn.drainTimeout
		if timeout <= 0 {
			timeout = defaultNotifDrainWait
		}
		rn.mu.Unlock()

		timer := time.NewTimer(timeout)
		defer timer.Stop()

		if rn.connReady != nil {
			select {
			case <-rn.connReady:
			case <-timer.C:
				rn.aborted.Store(true)
				rn.closeActiveConn()
				rn.closeErr = fmt.Errorf("%w (%v)", ErrNotifierWorkerStalled, timeout)
				return
			}
		}

		// Allow worker to drain remaining queued notifications within timeout
		drained := make(chan struct{})
		go func() {
			rn.wg.Wait()
			close(drained)
		}()

		select {
		case <-drained:
			// Drained cleanly
		case <-timer.C:
			// Abort remaining queue items and force close connection to interrupt worker
			rn.aborted.Store(true)
			rn.closeActiveConn()

			grace := defaultNotifStopGrace
			if timeout < grace {
				grace = timeout
			}
			if grace < minNotifStopGrace {
				grace = minNotifStopGrace
			}
			graceTimer := time.NewTimer(grace)
			defer graceTimer.Stop()

			select {
			case <-drained:
				rn.closeErr = fmt.Errorf("%w (%v)", ErrNotifierDrainTimeout, timeout)
			case <-graceTimer.C:
				rn.closeErr = fmt.Errorf("%w (%v)", ErrNotifierWorkerStalled, timeout)
			}
		}

		rn.closeActiveConn()
	})
	return rn.closeErr
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) worker() {
	defer rn.wg.Done()

	var conn io.WriteCloser
	if rn.connectFn != nil {
		conn = rn.connectFn()
	}

	// Store reference and signal readiness for Close() to use.
	// This must happen even if conn is nil, to prevent Close() from blocking on <-connReady.
	rn.connMu.Lock()
	rn.conn = conn
	rn.connMu.Unlock()
	close(rn.connReady)

	if conn == nil {
		rn.mu.Lock()
		rn.closed.Store(true)
		rn.mu.Unlock()
		error_handler.ReportInternalError("RemoteNotifier", "worker.connect", fmt.Errorf("failed to initialize connection"), "")
		return
	}
	defer rn.closeActiveConn()

	for n := range rn.notifChan {
		if rn.aborted.Load() {
			rn.droppedCount.Add(1)
			continue
		}
		data := rn.serialize(n)
		if data == nil {
			continue
		}

		// ManagedConnection handles reconnection internally
		_, err := conn.Write(data)
		if err != nil {
			if errors.Is(err, conn_manager.ErrNoConnection) {
				error_handler.ReportTransientReconnectWarning("RemoteNotifier", "worker.write", err, 10*time.Second)
			} else if !rn.aborted.Load() {
				error_handler.ReportInternalError("RemoteNotifier", "worker.write", err, n.Message)
			}
		}
	}
}

// -----------------------------------------------------------------------------

// serialize converts Notification to NotifierMsg Cap'n Proto format.
// It uses the locally replicated NotifierMsg schema.
func (rn *RemoteNotifier) serialize(n *models.NotifMessage) []byte {
	// Create a new Cap'n Proto message
	msg, seg, err := capnp.NewMessage(capnp.SingleSegment(nil))
	if err != nil {
		// Should not happen for new message
		return nil
	}

	// Create Root Struct
	notifMsg, err := notifier_schema.NewRootNotifierMsg(seg)
	if err != nil {
		return nil
	}

	// Set Fields (only populate non-empty text pointers to minimize Cap'n Proto arena allocations)
	if n.Message != "" {
		_ = notifMsg.SetMessage_(n.Message)
	}
	if n.Attachment != "" {
		_ = notifMsg.SetAttachment(n.Attachment)
	}
	if n.Level != "" {
		_ = notifMsg.SetLevel(n.Level)
	}

	// Set Tags
	if len(n.Tags) > 0 {
		tagList, err := notifMsg.NewTags(int32(len(n.Tags)))
		if err == nil {
			for i, t := range n.Tags {
				_ = tagList.Set(i, t)
			}
		}
	}

	// Marshal to bytes
	data, err := msg.MarshalPacked()
	if err != nil {
		return nil
	}
	return data
}
