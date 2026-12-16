// -----------------------------------------------------------------------------
// ESSENTIAL PROCESS:
// Asynchronous channel-buffered sink decoupling caller execution from
// underlying I/O latency. Failure policy: Drop-Newest + Throttled WARNING on
// buffer saturation; bounded drain timeout with fast abort on Close().
//
// DATA FLOW:
// 1. Receives LogEntry in non-blocking select buffer.
// 2. Background worker goroutine pops entries and retains references.
// 3. Delegates to downstream Sink and releases reference after write.
//
// KEY PARAMETERS:
// - buffer: Buffered channel queue.
// - next: Downstream target sink.
// - droppedCount: Atomic counter tracking entries dropped on buffer saturation or abort.
// - OnError: Optional callback for write failures.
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
	defaultWorkerStopGrace = 100 * time.Millisecond
	minWorkerStopGrace     = 20 * time.Millisecond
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

// AsyncSink wraps another sink and writes asynchronously using a buffered channel.
type AsyncSink struct {
	next              interfaces.Sink
	buffer            chan asyncItem
	closing           chan struct{}
	wg                sync.WaitGroup
	bufferSize        int
	drainTimeout      time.Duration
	closed            atomic.Bool
	aborted           atomic.Bool
	droppedCount      atomic.Uint64
	lastAlertNano     atomic.Int64
	lastAlertedDrops  atomic.Uint64
	dropAlertInterval atomic.Int64
	dropNotifier      interfaces.Notifier
	serviceName       string
	mu                sync.RWMutex
	OnError           func(error, *models.LogEntry)                     // Optional error handler
	OnDropAlert       func(droppedInWindow uint64, totalDropped uint64) // Optional throttled drop alert callback
}

// -----------------------------------------------------------------------------
func NewAsyncSink(next interfaces.Sink, bufferSize int) *AsyncSink {
	if bufferSize <= 0 {
		bufferSize = defaultAsyncBufferSize
	}
	s := &AsyncSink{
		next:         next,
		buffer:       make(chan asyncItem, bufferSize),
		closing:      make(chan struct{}),
		bufferSize:   bufferSize,
		drainTimeout: 2 * time.Second,
	}
	s.dropAlertInterval.Store(int64(60 * time.Second))
	s.wg.Add(1)
	go s.worker()
	return s
}

// -----------------------------------------------------------------------------
func (s *AsyncSink) SetOnError(onError func(error, *models.LogEntry)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.OnError = onError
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
	s.mu.Lock()
	defer s.mu.Unlock()
	s.OnDropAlert = fn
}

// -----------------------------------------------------------------------------
// SetDropNotifier attaches a Notifier (e.g., RemoteNotifier / Telegram) to receive throttled buffer saturation alerts.
func (s *AsyncSink) SetDropNotifier(n interfaces.Notifier, serviceName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropNotifier = n
	s.serviceName = serviceName
}

// -----------------------------------------------------------------------------
// SetDrainTimeout overrides the maximum duration Close() will wait for the buffer to drain.
func (s *AsyncSink) SetDrainTimeout(timeout time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainTimeout = timeout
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
				s.mu.RLock()
				svc := s.serviceName
				s.mu.RUnlock()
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
			s.mu.RLock()
			onErr := s.OnError
			s.mu.RUnlock()
			if onErr != nil {
				onErr(err, entry)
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
	s.mu.RLock()
	if s.closed.Load() {
		s.mu.RUnlock()
		if entry != nil {
			entry.Release()
		}
		return ErrSinkClosed
	}

	select {
	case s.buffer <- asyncItem{entry: entry}:
		s.mu.RUnlock()
		return nil
	default:
		// Release RLock BEFORE releasing entry or invoking drop alerts to avoid
		// recursive RWMutex.RLock deadlocks with concurrent Lock() callers.
		s.mu.RUnlock()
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
	done := make(chan struct{})

	s.mu.RLock()
	if s.closed.Load() {
		s.mu.RUnlock()
		return nil
	}
	timeout := s.drainTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case s.buffer <- asyncItem{flushDone: done}:
		s.mu.RUnlock()
	case <-s.closing:
		s.mu.RUnlock()
		return nil
	case <-timer.C:
		s.mu.RUnlock()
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
	now := time.Now().UnixNano()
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

	s.mu.RLock()
	svc := s.serviceName
	onDropAlert := s.OnDropAlert
	dropNotifier := s.dropNotifier
	s.mu.RUnlock()

	if svc == "" {
		svc = loggerName
	}
	if svc == "" {
		svc = "flexible-logger"
	}

	alertMsg := fmt.Sprintf("⚠️ [%s] AsyncSink buffer saturated: %d log(s) dropped in window (total dropped: %d)", svc, droppedInWindow, totalDropped)
	error_handler.ReportInternalError(svc, "AsyncSink.BufferOverflow", fmt.Errorf("%s", alertMsg), "")

	if onDropAlert != nil {
		onDropAlert(droppedInWindow, totalDropped)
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

	s.mu.Lock()
	close(s.buffer)
	timeout := s.drainTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	s.mu.Unlock()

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
