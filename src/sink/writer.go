package sink

// =============================================================================
// ESSENTIAL PROCESS: Thread-safe sink wrapping an arbitrary io.Writer (files, network connections, buffers) with a Serializer.
//
// DATA FLOW:
//   1. Accepts LogEntry and defers entry.Release().
//   2. Serializes entry using configured Serializer.
//   3. Acquires mutex lock and writes byte slice to io.Writer.
//
// KEY PARAMETERS:
//   - w: Target io.Writer destination.
//   - serializer: Formatter encoding LogEntry into bytes.
//   - mu: Mutex synchronizing writes.
// =============================================================================

import (
	"io"
	"os"
	"sync"
	"sync/atomic"

	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
)

// -----------------------------------------------------------------------------
// WriterSink wraps an io.Writer (like a file or socket).
type WriterSink struct {
	w           io.Writer
	serializer  interfaces.Serializer
	mu          sync.Mutex
	closeOnce   sync.Once
	closed      atomic.Bool
	writeErrors atomic.Uint64
}

// -----------------------------------------------------------------------------
func NewWriterSink(w io.Writer, serializer interfaces.Serializer) *WriterSink {
	return &WriterSink{
		w:          w,
		serializer: serializer,
	}
}

// -----------------------------------------------------------------------------
// WriteErrors returns the cumulative count of serialization, closed-sink, or I/O write failures.
func (s *WriterSink) WriteErrors() uint64 {
	return s.writeErrors.Load()
}

// -----------------------------------------------------------------------------
func (s *WriterSink) Write(entry *models.LogEntry) error {
	if entry != nil {
		defer entry.Release() // Release ownership on all paths
	}
	if s.closed.Load() || s.w == nil {
		s.writeErrors.Add(1)
		return ErrSinkClosed
	}
	data, err := s.serializer.Serialize(entry)
	if err != nil {
		s.writeErrors.Add(1)
		return err
	}
	s.mu.Lock()
	_, err = s.w.Write(data)
	s.mu.Unlock()
	if err != nil {
		s.writeErrors.Add(1)
	}
	return err
}

// -----------------------------------------------------------------------------
// Flush flushes or syncs the underlying writer when supported without closing it.
func (s *WriterSink) Flush() error {
	if s.closed.Load() || s.w == nil || s.w == os.Stdout || s.w == os.Stderr || s.w == os.Stdin {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if flusher, ok := s.w.(interfaces.Flusher); ok {
		return flusher.Flush()
	}
	if syncer, ok := s.w.(interface{ Sync() error }); ok {
		return syncer.Sync()
	}
	return nil
}

// -----------------------------------------------------------------------------
// Close marks the sink closed atomically and closes the underlying io.Closer.
// Close intentionally does not acquire s.mu so closing a network socket or
// ManagedConnection can interrupt a blocked in-flight Write during shutdown.
func (s *WriterSink) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		if s.w == os.Stdout || s.w == os.Stderr || s.w == os.Stdin {
			return
		}
		if closer, ok := s.w.(io.Closer); ok {
			err = closer.Close()
		}
	})
	return err
}
