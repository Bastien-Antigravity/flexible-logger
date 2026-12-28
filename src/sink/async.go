// -----------------------------------------------------------------------------
// ESSENTIAL PROCESS:
// Lock-free asynchronous channel-buffered sink decoupling caller execution from
// underlying I/O latency. Failure policy: Drop-Newest + Throttled WARNING on
// buffer saturation; atomic in-flight writer drain + bounded drain timeout with
// fast abort on Close().
//
// DATA FLOW:
// 1. Caller enters lock-free atomic writeState gate and enqueues LogEntry into
//    non-blocking buffered channel.
// 2. Background worker goroutine pops entries, retains references, writes to
//    downstream Sink, and releases references back to sync.Pool.
// 3. Close() sets closingBit, awaits active enqueuers, closes channel, and drains
//    within bounded timeout before fast-aborting remaining items.
//
// KEY PARAMETERS:
// - buffer: Bounded channel queue.
// - next: Downstream target sink.
// - writeState: Lock-free atomic counter + closingBit synchronizing Write/Flush/Close.
// - droppedCount: Atomic counter tracking entries dropped on saturation or abort.
// -----------------------------------------------------------------------------

package sink

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/error_handler"
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
)

// -----------------------------------------------------------------------------

const (
	defaultAsyncBufferSize = 1024
	defaultAsyncDrainWait  = 2 * time.Second
	defaultDropAlertWindow = 60 * time.Second
	defaultWorkerStopGrace = 100 * time.Millisecond
	minWorkerStopGrace     = 20 * time.Millisecond
	asyncClosingBit        = uint64(1) << 63
)

// ErrBufferFull is returned by AsyncSink.Write when the bounded buffer is saturated.
var ErrBufferFull = errors.New("buffer full, log dropped")

// ErrSinkClosed is returned when writing to a sink that has already been closed.
var ErrSinkClosed = errors.New("sink closed")

// ErrDrainTimeoutAborted is returned by AsyncSink.Close when drain timed out,
// remaining queued items were aborted, and the worker goroutine exited cleanly.
var ErrDrainTimeoutAborted = errors.New("async sink drain timeout: shutdown completed with remaining buffer aborted")

// ErrWorkerShutdownStalled is returned by AsyncSink.Close when drain timed out
// and the downstream sink failed to unblock the worker goroutine after Close().
var ErrWorkerShutdownStalled = errors.New("async sink drain timeout: worker stalled in uninterruptible downstream sink")

// -----------------------------------------------------------------------------

type asyncItem struct {
	entry     *models.LogEntry
	flushDone chan struct{}
}

type dropNotifierConfig struct {
	notifier    interfaces.Notifier
	serviceName string
}

// AsyncSink wraps another sink and writes asynchronously using a bounded channel
// with a lock-free atomic enqueue/shutdown gate.
type AsyncSink struct {
	next              interfaces.Sink
	buffer            chan asyncItem
	closing           chan struct{}
	writersDrained    chan struct{}
	wg                sync.WaitGroup
	bufferSize        int
	writeState        atomic.Uint64
	drainTimeoutNs    atomic.Int64
	closed            atomic.Bool
	aborted           atomic.Bool
	droppedCount      atomic.Uint64
	lastAlertNano     atomic.Int64
	lastAlertedDrops  atomic.Uint64
	dropAlertInterval atomic.Int64
	dropCfg           atomic.Pointer[dropNotifierConfig]
	onError           atomic.Pointer[func(error, *models.LogEntry)]
	onDropAlert       atomic.Pointer[func(droppedInWindow uint64, totalDropped uint64)]
}

// -----------------------------------------------------------------------------

func NewAsyncSink(next interfaces.Sink, bufferSize int) *AsyncSink {
	if bufferSize <= 0 {
		bufferSize = defaultAsyncBufferSize
	}
	s := &AsyncSink{
		next:           next,
		buffer:         make(chan asyncItem, bufferSize),
		closing:        make(chan struct{}),
		writersDrained: make(chan struct{}),
		bufferSize:     bufferSize,
	}
	s.drainTimeoutNs.Store(int64(defaultAsyncDrainWait))
	s.dropAlertInterval.Store(int64(defaultDropAlertWindow))
	s.wg.Add(1)
	go s.worker()
	return s
}

// -----------------------------------------------------------------------------

func (s *AsyncSink) enterEnqueue() bool {
	for {
		cur := s.writeState.Load()
		if cur&asyncClosingBit != 0 {
			return false
		}
		if s.writeState.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (s *AsyncSink) leaveEnqueue() {
	if s.writeState.Add(^uint64(0)) == asyncClosingBit && s.writersDrained != nil {
		close(s.writersDrained)
	}
}

func (s *AsyncSink) closeEnqueueAndWait() {
	for {
		cur := s.writeState.Load()
		if cur&asyncClosingBit != 0 {
			break
		}
		if s.writeState.CompareAndSwap(cur, cur|asyncClosingBit) {
			if cur == 0 && s.writersDrained != nil {
				close(s.writersDrained)
			}
			break
		}
	}
	if s.writersDrained != nil {
		<-s.writersDrained
	}
}

func (s *AsyncSink) getDrainTimeout() time.Duration {
	timeout := time.Duration(s.drainTimeoutNs.Load())
	if timeout <= 0 {
		return defaultAsyncDrainWait
	}
	return timeout
}

// -----------------------------------------------------------------------------

func (s *AsyncSink) SetOnError(onError func(error, *models.LogEntry)) {
	if onError == nil {
		s.onError.Store(nil)
		return
	}
	s.onError.Store(&onError)
}

// -----------------------------------------------------------------------------

// SetDropAlertInterval overrides the minimum duration between throttled buffer-drop alerts (default 60s).
func (s *AsyncSink) SetDropAlertInterval(interval time.Duration) {
	if interval < 0 {
		interval = 0
	}
	s.dropAlertInterval.Store(int64(interval))
}

// -----------------------------------------------------------------------------

// SetOnDropAlert registers an optional callback invoked at most once per dropAlertInterval when logs are dropped.
func (s *AsyncSink) SetOnDropAlert(fn func(droppedInWindow uint64, totalDropped uint64)) {
	if fn == nil {
		s.onDropAlert.Store(nil)
		return
	}
	s.onDropAlert.Store(&fn)
}

// -----------------------------------------------------------------------------

// SetDropNotifier attaches a Notifier (e.g., RemoteNotifier / Telegram) to receive throttled buffer saturation alerts.
func (s *AsyncSink) SetDropNotifier(n interfaces.Notifier, serviceName string) {
	s.dropCfg.Store(&dropNotifierConfig{
		notifier:    n,
		serviceName: serviceName,
	})
}

// -----------------------------------------------------------------------------

// SetDrainTimeout overrides the maximum duration Close() will wait for the buffer to drain.
func (s *AsyncSink) SetDrainTimeout(timeout time.Duration) {
	s.drainTimeoutNs.Store(int64(timeout))
}

// -----------------------------------------------------------------------------

func (s *AsyncSink) discardAbortedItem(item asyncItem) {
	if item.flushDone != nil {
		close(item.flushDone)
		return
	}
	if item.entry != nil {
		s.droppedCount.Add(1)
		item.entry.Release()
	}
}

// -----------------------------------------------------------------------------

func (s *AsyncSink) handleFlushItem(item asyncItem) {
	if s.next != nil {
		if flusher, ok := s.next.(interfaces.Flusher); ok {
			if err := flusher.Flush(); err != nil {
				svc := ""
				if cfg := s.dropCfg.Load(); cfg != nil {
					svc = cfg.serviceName
				}
				error_handler.ReportInternalError(svc, "AsyncSink.Flush", err, "")
			}
		}
	}
	close(item.flushDone)
}

// -----------------------------------------------------------------------------

func (s *AsyncSink) worker() {
	defer s.wg.Done()
	for item := range s.buffer {
		if s.aborted.Load() {
			s.discardAbortedItem(item)
			continue
		}
		if item.flushDone != nil {
			s.handleFlushItem(item)
			continue
		}

		entry := item.entry
		if entry == nil {
			continue
		}
		if s.next == nil {
			entry.Release()
			continue
		}

		// Retain the entry so it is not recycled back into the pool
		// by s.next.Write's deferred Release() while we are still processing it.
		entry.Retain()

		err := s.next.Write(entry)
		if err != nil {
			if fnPtr := s.onError.Load(); fnPtr != nil && *fnPtr != nil {
				(*fnPtr)(err, entry)
			} else {
				// Safely report error since we still hold a reference
				error_handler.ReportInternalError(entry.LoggerName, "AsyncSink.worker", err, entry.Message)
			}
		}

		// Release our own reference to recycle the entry back to the pool
		entry.Release()
	}
}

// -----------------------------------------------------------------------------

// DroppedCount returns the total number of log entries dropped due to buffer saturation or shutdown abort.
func (s *AsyncSink) DroppedCount() uint64 {
	return s.droppedCount.Load()
}

// -----------------------------------------------------------------------------

func (s *AsyncSink) Write(entry *models.LogEntry) error {
	if !s.enterEnqueue() {
		if entry != nil {
			entry.Release()
		}
		return ErrSinkClosed
	}

	select {
	case s.buffer <- asyncItem{entry: entry}:
		s.leaveEnqueue()
		return nil
	default:
		s.leaveEnqueue()
		total := s.droppedCount.Add(1)
		loggerName := ""
		if entry != nil {
			loggerName = entry.LoggerName
			entry.Release() // Drop = Release ownership
		}
		s.maybeTriggerDropAlert(total, loggerName)
		return ErrBufferFull
	}
}

// -----------------------------------------------------------------------------

// Flush waits for all previously queued log entries to be processed and flushed
// downstream without closing the sink.
func (s *AsyncSink) Flush() error {
	if !s.enterEnqueue() {
		return nil
	}

	done := make(chan struct{})
	timeout := s.getDrainTimeout()
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case s.buffer <- asyncItem{flushDone: done}:
		s.leaveEnqueue()
	case <-s.closing:
		s.leaveEnqueue()
		return nil
	case <-timer.C:
		s.leaveEnqueue()
		return fmt.Errorf("async sink flush enqueue timeout (%v)", timeout)
	}

	select {
	case <-done:
		return nil
	case <-s.closing:
		return nil
	case <-timer.C:
		return fmt.Errorf("async sink flush timeout (%v)", timeout)
	}
}

// -----------------------------------------------------------------------------

func (s *AsyncSink) maybeTriggerDropAlert(totalDropped uint64, loggerName string) {
	interval := s.dropAlertInterval.Load()
	now := time.Now().UTC().UnixNano()
	last := s.lastAlertNano.Load()

	if last != 0 && interval > 0 && (now-last) < interval {
		return
	}

	if !s.lastAlertNano.CompareAndSwap(last, now) {
		return
	}

	prevDrops := s.lastAlertedDrops.Swap(totalDropped)
	droppedInWindow := totalDropped
	if totalDropped >= prevDrops {
		droppedInWindow = totalDropped - prevDrops
	}
	if droppedInWindow == 0 {
		droppedInWindow = 1
	}

	svc := ""
	var dropNotifier interfaces.Notifier
	if cfg := s.dropCfg.Load(); cfg != nil {
		svc = cfg.serviceName
		dropNotifier = cfg.notifier
	}
	if svc == "" {
		svc = loggerName
	}
	if svc == "" {
		svc = "flexible-logger"
	}

	alertMsg := fmt.Sprintf("⚠️ [%s] AsyncSink buffer saturated: %d log(s) dropped in window (total dropped: %d)", svc, droppedInWindow, totalDropped)
	error_handler.ReportInternalWarning(svc, "AsyncSink.BufferOverflow", alertMsg)

	if fnPtr := s.onDropAlert.Load(); fnPtr != nil && *fnPtr != nil {
		(*fnPtr)(droppedInWindow, totalDropped)
	}

	if dropNotifier != nil {
		_ = dropNotifier.Notify(&models.NotifMessage{
			Message: alertMsg,
			Level:   models.LevelWarning.String(),
			Tags:    []string{"telegram"},
		})
	}
}

// -----------------------------------------------------------------------------

func (s *AsyncSink) closeDownstream() error {
	if s.next == nil {
		return nil
	}
	return s.next.Close()
}

// -----------------------------------------------------------------------------

func (s *AsyncSink) Close() error {
	if s.closed.Swap(true) {
		return nil // Already closed
	}
	close(s.closing)
	s.closeEnqueueAndWait()
	close(s.buffer)

	timeout := s.getDrainTimeout()
	drained := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(drained)
	}()

	drainTimer := time.NewTimer(timeout)
	defer drainTimer.Stop()

	select {
	case <-drained:
		return s.closeDownstream()
	case <-drainTimer.C:
		// Signal worker to fast-drain remaining queued items without calling downstream Write,
		// then close the downstream sink to interrupt any blocked in-flight write.
		s.aborted.Store(true)
		closeErr := s.closeDownstream()

		grace := defaultWorkerStopGrace
		if timeout < grace {
			grace = timeout
		}
		if grace < minWorkerStopGrace {
			grace = minWorkerStopGrace
		}
		graceTimer := time.NewTimer(grace)
		defer graceTimer.Stop()

		select {
		case <-drained:
			if closeErr != nil {
				return fmt.Errorf("%w (%v): downstream close failed: %v", ErrDrainTimeoutAborted, timeout, closeErr)
			}
			return fmt.Errorf("%w (%v)", ErrDrainTimeoutAborted, timeout)
		case <-graceTimer.C:
			if closeErr != nil {
				return fmt.Errorf("%w (%v): downstream close failed: %v", ErrWorkerShutdownStalled, timeout, closeErr)
			}
			return fmt.Errorf("%w (%v)", ErrWorkerShutdownStalled, timeout)
		}
	}
}
