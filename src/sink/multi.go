package sink

// =============================================================================
// ESSENTIAL PROCESS:
// Fan-out sink broadcasting a single LogEntry across multiple downstream
// destination sinks using atomic reference counting and structured error joining.
//
// DATA FLOW:
//   1. Receives LogEntry with initial refCount=1.
//   2. Retains entry for each additional sink in the group.
//   3. Dispatches entry to all registered child sinks.
//   4. Joins child errors via errors.Join preserving sentinel errors.Is checks.
//
// KEY PARAMETERS:
//   - sinks: Slice of downstream destination sinks.
//   - MultiSink: Fan-out sink manager.
// =============================================================================

import (
	"errors"
	"sync"

	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
)

// -----------------------------------------------------------------------------

// MultiSink broadcasts a LogEntry to multiple underlying Sinks.
// It implements the Fan-Out pattern.
type MultiSink struct {
	sinks     []interfaces.Sink
	closeOnce sync.Once
}

// -----------------------------------------------------------------------------

func NewMultiSink(sinks ...interfaces.Sink) *MultiSink {
	return &MultiSink{
		sinks: sinks,
	}
}

// -----------------------------------------------------------------------------

func (ms *MultiSink) Write(entry *models.LogEntry) error {
	// Handle zero sinks case to prevent memory leak
	if len(ms.sinks) == 0 {
		if entry != nil {
			entry.Release()
		}
		return nil
	}

	// Fan-out: We need to send the entry to N sinks.
	// The entry currently has RefCount=1 (from caller).
	// We need TotalRefs = N, so we add N-1.
	for i := 0; i < len(ms.sinks)-1; i++ {
		entry.Retain()
	}

	var errs []error
	for _, s := range ms.sinks {
		if err := s.Write(entry); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// -----------------------------------------------------------------------------

// Flush flushes all child sinks that implement interfaces.Flusher.
func (ms *MultiSink) Flush() error {
	var errs []error
	for _, s := range ms.sinks {
		if flusher, ok := s.(interfaces.Flusher); ok {
			if err := flusher.Flush(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// -----------------------------------------------------------------------------

func (ms *MultiSink) Close() error {
	var err error
	ms.closeOnce.Do(func() {
		var errs []error
		for _, s := range ms.sinks {
			if sErr := s.Close(); sErr != nil {
				errs = append(errs, sErr)
			}
		}
		err = errors.Join(errs...)
	})
	return err
}
