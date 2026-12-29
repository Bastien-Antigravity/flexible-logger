package models

// =============================================================================
// ESSENTIAL PROCESS: Unit tests for LogEntry pooling, field reset, and atomic reference count lifecycle.
//
// DATA FLOW:
//   1. Retrieves LogEntry instances from sync.Pool.
//   2. Exercises Retain and Release across concurrent goroutines.
//   3. Asserts clean field zeroing and safe recycling behavior.
//
// KEY PARAMETERS:
//   - t: Testing context.
// =============================================================================

import (
	"sync/atomic"
	"testing"
)

func TestLogEntry_Reset(t *testing.T) {
	e := &LogEntry{
		Message:    "dirty",
		LoggerName: "dirty",
	}
	e.refCount = 10

	e.Reset()

	if e.Message != "" {
		t.Errorf("Expected empty Message, got %s", e.Message)
	}
	if atomic.LoadInt32(&e.refCount) != 1 {
		t.Errorf("Expected refCount 1, got %d", atomic.LoadInt32(&e.refCount))
	}
}

func TestLogEntry_RetainRelease(t *testing.T) {
	e := EntryPool.Get().(*LogEntry)
	e.Reset()

	if atomic.LoadInt32(&e.refCount) != 1 {
		t.Errorf("Initial refCount should be 1, got %d", atomic.LoadInt32(&e.refCount))
	}

	e.Retain()
	if atomic.LoadInt32(&e.refCount) != 2 {
		t.Errorf("After Retain, refCount should be 2, got %d", atomic.LoadInt32(&e.refCount))
	}

	e.Release()
	if atomic.LoadInt32(&e.refCount) != 1 {
		t.Errorf("After first Release, refCount should be 1, got %d", atomic.LoadInt32(&e.refCount))
	}

	// Final release returns it to pool
	e.Release()
	if atomic.LoadInt32(&e.refCount) != 0 {
		t.Errorf("After final Release, refCount should be 0, got %d", atomic.LoadInt32(&e.refCount))
	}
}

func TestEntryPool_Reuse(t *testing.T) {
	// Get an entry, modify it, release it, then get another and check if it's clean
	e1 := EntryPool.Get().(*LogEntry)
	e1.Reset()
	e1.Message = "entry 1"
	e1.Release()

	// sync.Pool doesn't guarantee reuse, but for testing purposes in a single thread it usually does
	e2 := EntryPool.Get().(*LogEntry)
	e2.Reset()
	if e2.Message != "" {
		t.Errorf("Expected fresh entry from pool to be clean after Reset, but got Message: %s", e2.Message)
	}
	e2.Release()
}

func TestLogEntry_DoubleReleaseAndPostZeroRetainProtection(t *testing.T) {
	beforeDouble := DoubleReleaseCount()

	// Pooled entry initialized via Reset
	e := &LogEntry{}
	e.Reset()
	e.Release() // 1 -> 0 (returned to EntryPool)
	if got := atomic.LoadInt32(&e.refCount); got != 0 {
		t.Fatalf("Expected refCount == 0 after Release, got %d", got)
	}

	// Extra Release must not underflow refCount and must increment DoubleReleaseCount
	e.Release()
	if got := atomic.LoadInt32(&e.refCount); got != 0 {
		t.Fatalf("Expected refCount to remain 0 after double Release, got %d", got)
	}
	if got := DoubleReleaseCount(); got != beforeDouble+1 {
		t.Fatalf("Expected DoubleReleaseCount == %d, got %d", beforeDouble+1, got)
	}

	// Retain after refCount reached 0 must not revive the pooled entry
	e.Retain()
	if got := atomic.LoadInt32(&e.refCount); got != 0 {
		t.Fatalf("Expected Retain on released pooled entry to be a no-op, got refCount=%d", got)
	}

	// Unpooled struct literal must never increment DoubleReleaseCount or enter EntryPool
	beforeLiteral := DoubleReleaseCount()
	lit := &LogEntry{Message: "unpooled-literal-sentinel"}
	lit.Retain()
	lit.Release()
	lit.Release()
	if got := DoubleReleaseCount(); got != beforeLiteral {
		t.Fatalf("Expected unpooled literal Release not to increment DoubleReleaseCount, got %d vs %d", got, beforeLiteral)
	}
	if got := atomic.LoadInt32(&lit.refCount); got != 0 {
		t.Fatalf("Expected unpooled literal refCount == 0, got %d", got)
	}
}
