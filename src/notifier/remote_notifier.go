package notifier

// =============================================================================
// ESSENTIAL PROCESS:
// Lock-free asynchronous Cap'n Proto notification dispatcher streaming alerts
// over SafeSocket TCP to notif-server. Failure policy: Drop-Newest + throttled
// WARNING on saturation; atomic in-flight sender drain + bounded drain timeout
// with fast abort on Close().
//
// DATA FLOW:
//   1. Caller enters lock-free atomic sendState gate and queues NotifMessage.
//   2. Background worker serializes message using canonical SSoT Cap'n Proto
//      NotifierMsg schema with pooled arena release.
//   3. Transmits binary frames over managed SafeSocket connection.
//
// KEY PARAMETERS:
//   - notifChan: Bounded channel buffering alert messages.
//   - connectFn: Connection initializer returning managed io.WriteCloser.
//   - sendState: Lock-free atomic counter + closingBit synchronizing Notify/Close.
//   - conn: Atomic pointer to active io.WriteCloser for lock-free close interruption.
// =============================================================================

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/error_handler"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"

	toolbox_config "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/config"
	"github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/conn_manager"
	notifier_schema "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/schemas/notifier"

	capnp "capnproto.org/go/capnp/v3"
)

// -----------------------------------------------------------------------------

const (
	defaultNotifBufferSize  = 1000
	defaultNotifDrainWait   = 2 * time.Second
	defaultNotifAlertWindow = 60 * time.Second
	defaultNotifStopGrace   = 100 * time.Millisecond
	minNotifStopGrace       = 20 * time.Millisecond
	notifClosingBit         = uint64(1) << 63
)

// RemoteNotifier sends notifications to a remote NotifServer using lock-free
// atomic send/shutdown coordination.
type RemoteNotifier struct {
	appName           string
	notifChan         chan *models.NotifMessage
	sendersDrained    chan struct{}
	wg                sync.WaitGroup
	connectFn         func() io.WriteCloser
	conn              atomic.Pointer[io.WriteCloser]
	connReady         chan struct{}
	closeOnce         sync.Once
	closeErr          error
	sendState         atomic.Uint64
	drainTimeoutNs    atomic.Int64
	aborted           atomic.Bool
	droppedCount      atomic.Uint64
	lastAlertNano     atomic.Int64
	lastAlertedDrops  atomic.Uint64
	dropAlertInterval atomic.Int64
	onDropAlert       atomic.Pointer[func(droppedInWindow uint64, totalDropped uint64)]
}

// -----------------------------------------------------------------------------

func newRemoteNotifierWithConn(appName string, bufferSize int, connectFn func() io.WriteCloser) *RemoteNotifier {
	if bufferSize <= 0 {
		bufferSize = defaultNotifBufferSize
	}
	rn := &RemoteNotifier{
		appName:        appName,
		notifChan:      make(chan *models.NotifMessage, bufferSize),
		sendersDrained: make(chan struct{}),
		connectFn:      connectFn,
		connReady:      make(chan struct{}),
	}
	rn.drainTimeoutNs.Store(int64(defaultNotifDrainWait))
	rn.dropAlertInterval.Store(int64(defaultNotifAlertWindow))
	rn.wg.Add(1)
	go rn.worker()
	return rn
}

// -----------------------------------------------------------------------------

// NewRemoteNotifierWithDialer creates a RemoteNotifier using a custom connection dialer.
func NewRemoteNotifierWithDialer(appName string, bufferSize int, connectFn func() io.WriteCloser) *RemoteNotifier {
	return newRemoteNotifierWithConn(appName, bufferSize, connectFn)
}

// -----------------------------------------------------------------------------

// NewRemoteNotifierFromAppConfig constructs a RemoteNotifier bound to a validated AppConfig,
// resolving notif_server via GetListenAddr and propagating local TLS/mTLS configuration.
func NewRemoteNotifierFromAppConfig(ac *toolbox_config.AppConfig, appName string) (*RemoteNotifier, error) {
	if ac == nil || ac.Config == nil {
		return nil, errors.New("RemoteNotifier requires non-nil AppConfig")
	}
	addr, err := ac.GetListenAddr("notif_server")
	if err != nil {
		return nil, fmt.Errorf("resolving notif_server capability: %w", err)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid notif_server address %q: %w", addr, err)
	}

	nm := conn_manager.NewNetworkManager(ac, nil).WithPolicy(-1, 100, 2000, 1000, 1.2, 0.1)
	nm.OnError = func(attempt int, err error, source string, msg string) {
		error_handler.ReportTransientReconnectWarning("RemoteNotifier", source, err, 10*time.Second)
	}
	ep := conn_manager.NewEndpoint(host, port, ac.GetPublicIP(), "auto-hello:"+appName)

	return newRemoteNotifierWithConn(appName, defaultNotifBufferSize, func() io.WriteCloser {
		return nm.ConnectEndpoint(ep, conn_manager.ModeNonBlocking)
	}), nil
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

func (rn *RemoteNotifier) enterSend() bool {
	for {
		cur := rn.sendState.Load()
		if cur&notifClosingBit != 0 {
			return false
		}
		if rn.sendState.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (rn *RemoteNotifier) leaveSend() {
	if rn.sendState.Add(^uint64(0)) == notifClosingBit && rn.sendersDrained != nil {
		close(rn.sendersDrained)
	}
}

func (rn *RemoteNotifier) markClosed() {
	for {
		cur := rn.sendState.Load()
		if cur&notifClosingBit != 0 {
			return
		}
		if rn.sendState.CompareAndSwap(cur, cur|notifClosingBit) {
			if cur == 0 && rn.sendersDrained != nil {
				close(rn.sendersDrained)
			}
			return
		}
	}
}

func (rn *RemoteNotifier) closeSendAndWait() {
	rn.markClosed()
	if rn.sendersDrained != nil {
		<-rn.sendersDrained
	}
}

func (rn *RemoteNotifier) getDrainTimeout() time.Duration {
	timeout := time.Duration(rn.drainTimeoutNs.Load())
	if timeout <= 0 {
		return defaultNotifDrainWait
	}
	return timeout
}

// -----------------------------------------------------------------------------

// SetDrainTimeout overrides the maximum duration Close() waits for queued notifications to drain.
func (rn *RemoteNotifier) SetDrainTimeout(timeout time.Duration) {
	rn.drainTimeoutNs.Store(int64(timeout))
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
	if fn == nil {
		rn.onDropAlert.Store(nil)
		return
	}
	rn.onDropAlert.Store(&fn)
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) Notify(n *models.NotifMessage) error {
	if !rn.enterSend() {
		return ErrNotifierClosed
	}

	select {
	case rn.notifChan <- n:
		rn.leaveSend()
		return nil
	default:
		rn.leaveSend()
		total := rn.droppedCount.Add(1)
		rn.maybeTriggerDropAlert(total)
		return ErrNotifierBufferFull
	}
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) maybeTriggerDropAlert(totalDropped uint64) {
	interval := rn.dropAlertInterval.Load()
	now := time.Now().UTC().UnixNano()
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

	svc := rn.appName
	if svc == "" {
		svc = "RemoteNotifier"
	}
	errMsg := fmt.Errorf("%d remote notification(s) dropped in window (total dropped: %d)", droppedInWindow, totalDropped)
	error_handler.ReportTransientReconnectWarning(svc, "RemoteNotifier.BufferOverflow", errMsg, time.Duration(interval))

	if fnPtr := rn.onDropAlert.Load(); fnPtr != nil && *fnPtr != nil {
		(*fnPtr)(droppedInWindow, totalDropped)
	}
}

// -----------------------------------------------------------------------------

// DroppedCount returns the total number of remote notifications dropped due to buffer saturation or shutdown abort.
func (rn *RemoteNotifier) DroppedCount() uint64 {
	return rn.droppedCount.Load()
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) closeActiveConn() {
	if ptr := rn.conn.Swap(nil); ptr != nil && *ptr != nil {
		_ = (*ptr).Close()
	}
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) Close() error {
	rn.closeOnce.Do(func() {
		rn.closeSendAndWait()
		close(rn.notifChan)

		timeout := rn.getDrainTimeout()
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
	if conn != nil {
		rn.conn.Store(&conn)
	}
	close(rn.connReady)

	if conn == nil {
		rn.markClosed()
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

// serialize converts Notification to canonical SSoT NotifierMsg Cap'n Proto format
// and recycles the single-segment arena via msg.Release().
func (rn *RemoteNotifier) serialize(n *models.NotifMessage) []byte {
	msg, seg, err := capnp.NewMessage(capnp.SingleSegment(nil))
	if err != nil {
		return nil
	}
	defer msg.Release()

	notifMsg, err := notifier_schema.NewRootNotifierMsg(seg)
	if err != nil {
		return nil
	}

	// Populate only non-empty text pointers to minimize Cap'n Proto arena allocations.
	if n.Message != "" {
		_ = notifMsg.SetMessage_(n.Message)
	}
	if n.Attachment != "" {
		_ = notifMsg.SetAttachment(n.Attachment)
	}
	if n.Level != "" {
		_ = notifMsg.SetLevel(n.Level)
	}

	if len(n.Tags) > 0 {
		tagList, err := notifMsg.NewTags(int32(len(n.Tags)))
		if err == nil {
			for i, t := range n.Tags {
				_ = tagList.Set(i, t)
			}
		}
	}

	data, err := msg.MarshalPacked()
	if err != nil {
		return nil
	}
	return data
}
