package notifier

// =============================================================================
// ESSENTIAL PROCESS: Asynchronous Cap'n Proto notification dispatcher streaming alerts over SafeSocket TCP to notif-server.
//
// DATA FLOW:
//   1. Queues NotifMessage instances into internal buffered channel.
//   2. Background worker serializes message using Cap'n Proto NotifierMsg schema.
//   3. Transmits binary frames over managed SafeSocket connection.
//
// KEY PARAMETERS:
//   - notifChan: Internal channel buffering alert messages.
//   - netManager: Connection manager handling exponential backoff reconnects.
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

// RemoteNotifier sends notifications to a remote govenv NotifServer.
type RemoteNotifier struct {
	ip           *string
	port         *string
	publicIP     *string
	appName      string
	notifChan    chan *models.NotifMessage
	wg           sync.WaitGroup
	netManager   *conn_manager.NetworkManager
	conn         io.WriteCloser // stored reference for clean shutdown
	connMu       sync.Mutex     // guards conn reference
	connReady    chan struct{}  // signals that conn has been initialized
	closeOnce    sync.Once
	mu           sync.RWMutex
	closed       atomic.Bool
	droppedCount atomic.Uint64
}

// -----------------------------------------------------------------------------

func NewRemoteNotifier(ip, port, publicIP *string, appName string) *RemoteNotifier {
	// We use the Performance Strategy for notifications as they should be non-blocking
	nm := conn_manager.NewPerformanceStrategy(nil)
	nm.OnError = func(attempt int, err error, source string, msg string) {
		error_handler.ReportTransientReconnectWarning("RemoteNotifier", source, err, 10*time.Second)
	}

	rn := &RemoteNotifier{
		ip:         ip,
		port:       port,
		publicIP:   publicIP,
		appName:    appName,
		notifChan:  make(chan *models.NotifMessage, 1000),
		netManager: nm,
		connReady:  make(chan struct{}),
	}
	rn.wg.Add(1)
	go rn.worker()
	return rn
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) Notify(n *models.NotifMessage) error {
	rn.mu.RLock()
	defer rn.mu.RUnlock()

	if rn.closed.Load() {
		return fmt.Errorf("notifier closed")
	}

	select {
	case rn.notifChan <- n:
		return nil
	default:
		rn.droppedCount.Add(1)
		return fmt.Errorf("notification buffer full")
	}
}

// -----------------------------------------------------------------------------

// DroppedCount returns the total number of remote notifications dropped due to buffer saturation.
func (rn *RemoteNotifier) DroppedCount() uint64 {
	return rn.droppedCount.Load()
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) Close() error {
	rn.closeOnce.Do(func() {
		rn.mu.Lock()
		rn.closed.Store(true)
		close(rn.notifChan)
		rn.mu.Unlock()

		<-rn.connReady

		// Allow worker to drain remaining queued notifications
		drained := make(chan struct{})
		go func() {
			rn.wg.Wait()
			close(drained)
		}()

		select {
		case <-drained:
			// Drained cleanly
		case <-time.After(2 * time.Second):
			// Timeout reached while draining; force close connection to break worker
			rn.connMu.Lock()
			if rn.conn != nil {
				_ = rn.conn.Close()
				rn.conn = nil
			}
			rn.connMu.Unlock()
			<-drained
		}

		rn.connMu.Lock()
		if rn.conn != nil {
			_ = rn.conn.Close()
			rn.conn = nil
		}
		rn.connMu.Unlock()
	})
	return nil
}

// -----------------------------------------------------------------------------

func (rn *RemoteNotifier) worker() {
	defer rn.wg.Done()

	conn := rn.netManager.Connect(rn.ip, rn.port, rn.publicIP, "auto-hello:"+rn.appName, conn_manager.ModeNonBlocking)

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
	defer func() {
		rn.connMu.Lock()
		if rn.conn != nil {
			_ = rn.conn.Close()
			rn.conn = nil
		}
		rn.connMu.Unlock()
	}()

	for n := range rn.notifChan {
		data := rn.serialize(n)
		if data == nil {
			continue
		}

		// ManagedConnection handles reconnection internally
		_, err := conn.Write(data)
		if err != nil {
			if errors.Is(err, conn_manager.ErrNoConnection) {
				error_handler.ReportTransientReconnectWarning("RemoteNotifier", "worker.write", err, 10*time.Second)
			} else {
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
