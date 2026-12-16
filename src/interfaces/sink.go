package interfaces

// =============================================================================
// ESSENTIAL PROCESS: Destination sink interface defining standard Write and Close contracts for log routing.
//
// DATA FLOW:
//   1. Ingests LogEntry pointer and forwards to transport medium.
//   2. Enforces entry reference count lifecycle management.
//   3. Closes underlying files, network streams, or buffer workers.
//
// KEY PARAMETERS:
//   - Sink: Unified destination abstraction for Console, Writer, Async, and Multi sinks.
// =============================================================================

import "github.com/Bastien-Antigravity/flexible-logger/src/models"

// -----------------------------------------------------------------------------
// Sink defines where log entries are written.
//
// Ownership Contract:
//   - Callers transfer ownership of exactly one LogEntry reference to Write(entry).
//   - Every Sink implementation MUST consume that reference by calling entry.Release()
//     on EVERY execution path, including normal completion, serialization or I/O errors,
//     buffer-saturation drops, and writes to an already-closed sink.
//   - Sinks that retain entry after Write returns (such as asynchronous channel workers)
//     or fan out to N downstream sinks (such as MultiSink) MUST call entry.Retain() for
//     each additional consumer before handoff, and each consumer must call entry.Release()
//     once finished.
//   - Callers MUST NOT read or mutate entry fields after Write returns unless they called
//     entry.Retain() beforehand.
type Sink interface {
	// -------------------------------------------------------------------------
	// Write writes a log entry to the sink and consumes exactly one ownership reference
	// via entry.Release() on all paths (including errors and drops).
	Write(entry *models.LogEntry) error

	// -------------------------------------------------------------------------
	// Close flushes/stops the sink and releases underlying resources.
	Close() error
}

// -----------------------------------------------------------------------------
// Flusher is an optional interface implemented by sinks and loggers that buffer
// entries in memory or OS page cache and support non-destructive flushing.
type Flusher interface {
	// Flush drains queued entries and flushes downstream buffers without closing.
	Flush() error
}
