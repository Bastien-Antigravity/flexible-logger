package models

// =============================================================================
// ESSENTIAL PROCESS: Core LogEntry model representing structured log events with atomic reference counting for low-allocation sync.Pool recycling.
//
// DATA FLOW:
//   1. Allocated from global sync.Pool.
//   2. Populated with timestamp, severity, payload, and caller metadata.
//   3. Passed across sinks with atomic Retain / Release ref-counting.
//   4. Recycled back to sync.Pool when ref-count reaches zero.
//
// KEY PARAMETERS:
//   - LogEntry: Core event model.
//   - refCount: Atomic counter governing pool recycling.
//   - pooled: Marks entries acquired via Reset() for safe EntryPool recycling.
// =============================================================================

import (
	"sync/atomic"
	"time"
)

var doubleReleaseCount atomic.Uint64

// -----------------------------------------------------------------------------

// DoubleReleaseCount returns the cumulative number of extra Release calls
// detected on already-released pooled LogEntry instances.
func DoubleReleaseCount() uint64 {
	return doubleReleaseCount.Load()
}

// -----------------------------------------------------------------------------
// LogEntry represents a single log message.
// It is designed to be pooled to reduce allocations.
type LogEntry struct {
	Timestamp    time.Time `json:"timestamp"`
	Level        Level     `json:"level"`
	Message      string    `json:"message"`
	Hostname     string    `json:"hostname"`
	LoggerName   string    `json:"loggerName"`
	Module       string    `json:"module,omitempty"`
	Filename     string    `json:"filename"`
	FunctionName string    `json:"functionName"`
	LineNumber   string    `json:"lineNumber"`
	ProcessID    string    `json:"processID"`
	ProcessName  string    `json:"processName"`
	ThreadID     string    `json:"threadID,omitempty"`
	ThreadName   string    `json:"threadName,omitempty"`
	StackTrace   string    `json:"stackTrace,omitempty"`
	ServiceName  string    `json:"serviceName,omitempty"`
	PathName     string    `json:"pathName,omitempty"`

	// refCount manages the lifecycle of the entry across multiple sinks.
	refCount int32
	// pooled marks entries initialized via Reset() so direct struct literals are never recycled into EntryPool.
	pooled bool
}

// -----------------------------------------------------------------------------
// Reset clears the LogEntry for reuse and marks it as pool-managed with refCount=1.
func (e *LogEntry) Reset() {
	*e = LogEntry{pooled: true}
	atomic.StoreInt32(&e.refCount, 1)
}

// -----------------------------------------------------------------------------
// Retain increments the reference count.
// Must be called when passing the entry to an additional async consumer.
// For pooled entries, Retain refuses to revive an entry whose refCount already reached zero.
func (e *LogEntry) Retain() {
	if !e.pooled {
		atomic.AddInt32(&e.refCount, 1)
		return
	}
	for {
		cur := atomic.LoadInt32(&e.refCount)
		if cur <= 0 {
			return
		}
		if atomic.CompareAndSwapInt32(&e.refCount, cur, cur+1) {
			return
		}
	}
}

// -----------------------------------------------------------------------------
// Release decrements the reference count and returns a pooled entry to EntryPool when it reaches zero.
// Extra Release calls on already-released pooled entries are ignored safely and counted in DoubleReleaseCount().
func (e *LogEntry) Release() {
	if !e.pooled {
		for {
			cur := atomic.LoadInt32(&e.refCount)
			if cur <= 0 {
				return
			}
			if atomic.CompareAndSwapInt32(&e.refCount, cur, cur-1) {
				return
			}
		}
	}
	for {
		cur := atomic.LoadInt32(&e.refCount)
		if cur <= 0 {
			doubleReleaseCount.Add(1)
			return
		}
		if atomic.CompareAndSwapInt32(&e.refCount, cur, cur-1) {
			if cur == 1 {
				EntryPool.Put(e)
			}
			return
		}
	}
}
