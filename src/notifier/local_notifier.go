package notifier

// =============================================================================
// ESSENTIAL PROCESS: In-process notification dispatcher routing alerts to local Go channels for reactive event handling. Failure policy: Drop-Newest on full queue; lock-synchronized send prevents channel-close panics.
//
// DATA FLOW:
//   1. Accepts incoming NotifMessage from LogEngine.
//   2. Performs non-blocking delivery to subscriber channel under RLock.
//   3. Tracks drops via atomic counter when queue is full.
//
// KEY PARAMETERS:
//   - notifChan: User-provided channel receiving notifications.
//   - droppedCount: Atomic counter tracking overflow drops.
// =============================================================================

import (
	"errors"
	"sync"
	"sync/atomic"

	"github.com/Bastien-Antigravity/flexible-logger/src/models"
)

// -----------------------------------------------------------------------------

var (
	// ErrNoLocalQueue is returned when LocalNotifier.Notify is called before a channel is bound.
	ErrNoLocalQueue = errors.New("no local queue bound")
	// ErrNotifierClosed is returned when Notify is called after Close.
	ErrNotifierClosed = errors.New("notifier closed")
	// ErrNotifierBufferFull is returned when a notifier's bounded queue is saturated.
	ErrNotifierBufferFull = errors.New("notification buffer full")
	// ErrNotifierDrainTimeout is returned by RemoteNotifier.Close when drain timed out and remaining notifications were aborted.
	ErrNotifierDrainTimeout = errors.New("remote notifier drain timeout: remaining queue aborted")
	// ErrNotifierWorkerStalled is returned by RemoteNotifier.Close when drain timed out and the worker did not exit after closing transport.
	ErrNotifierWorkerStalled = errors.New("remote notifier drain timeout: worker stalled")
)

// -----------------------------------------------------------------------------

// LocalNotifier sends notifications to a local channel instead of a network socket.
type LocalNotifier struct {
	mu           sync.RWMutex
	notifChan    chan *models.NotifMessage
	closed       bool
	droppedCount atomic.Uint64
}

// -----------------------------------------------------------------------------

func NewLocalNotifier() *LocalNotifier {
	return &LocalNotifier{}
}

// -----------------------------------------------------------------------------

// SetQueue binds or unbinds (nil) the local notification channel.
// Because Notify holds RLock across its non-blocking send, once SetQueue(nil) returns,
// zero in-flight sends remain on the previous channel and the caller may safely close it.
func (ln *LocalNotifier) SetQueue(q chan *models.NotifMessage) {
	ln.mu.Lock()
	defer ln.mu.Unlock()
	ln.notifChan = q
	if q != nil {
		ln.closed = false
	}
}

// -----------------------------------------------------------------------------

func (ln *LocalNotifier) Notify(n *models.NotifMessage) error {
	// Holding RLock across the non-blocking select guarantees zero blocking
	// while synchronizing in-flight sends with SetQueue(nil) and Close().
	ln.mu.RLock()
	defer ln.mu.RUnlock()

	if ln.closed {
		return ErrNotifierClosed
	}
	if ln.notifChan == nil {
		return ErrNoLocalQueue
	}

	select {
	case ln.notifChan <- n:
		return nil
	default:
		ln.droppedCount.Add(1)
		return ErrNotifierBufferFull
	}
}

// -----------------------------------------------------------------------------

// DroppedCount returns the total number of notifications dropped due to local queue saturation.
func (ln *LocalNotifier) DroppedCount() uint64 {
	return ln.droppedCount.Load()
}

// -----------------------------------------------------------------------------

// Close marks LocalNotifier closed and unbinds the channel reference under write lock.
// It does not close the caller-owned channel; once Close() returns, the caller may safely close it.
func (ln *LocalNotifier) Close() error {
	ln.mu.Lock()
	defer ln.mu.Unlock()
	ln.closed = true
	ln.notifChan = nil
	return nil
}
