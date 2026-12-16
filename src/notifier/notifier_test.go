package notifier

// =============================================================================
// ESSENTIAL PROCESS: Unit tests for LocalNotifier and RemoteNotifier under synchronous and asynchronous conditions.
//
// DATA FLOW:
//   1. Tests local channel delivery and queue overflow handling.
//   2. Validates RemoteNotifier background worker initialization and teardown.
//
// KEY PARAMETERS:
//   - t: Testing harness.
// =============================================================================

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/models"
)

func TestLocalNotifier_Notify(t *testing.T) {
	ln := NewLocalNotifier()
	ch := make(chan *models.NotifMessage, 1)
	ln.SetQueue(ch)

	msg := &models.NotifMessage{Message: "Test Notif"}
	err := ln.Notify(msg)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	received := <-ch
	if received.Message != "Test Notif" {
		t.Errorf("Expected 'Test Notif', got '%s'", received.Message)
	}
}

func TestLocalNotifier_NoQueue(t *testing.T) {
	ln := NewLocalNotifier()
	msg := &models.NotifMessage{Message: "Test Notif"}
	err := ln.Notify(msg)
	if err == nil {
		t.Error("Expected error when no queue is bound, got nil")
	}
}

func TestRemoteNotifier_Notify(t *testing.T) {
	// RemoteNotifier starts a worker and attempts to connect.
	// For unit testing Notify() without a real server, we can verify it queues correctly.
	ip := "127.0.0.1"
	port := "9999"
	publicIP := "127.0.0.1"

	rn := NewRemoteNotifier(&ip, &port, &publicIP, "test-app")
	// Ensure we close to avoid goroutine leak
	defer rn.Close()

	msg := &models.NotifMessage{Message: "Remote Test"}
	err := rn.Notify(msg)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
}

// -----------------------------------------------------------------------------

func TestLocalNotifier_BufferFull_IncrementsDroppedCount(t *testing.T) {
	ln := NewLocalNotifier()
	ch := make(chan *models.NotifMessage, 1)
	ln.SetQueue(ch)

	if err := ln.Notify(&models.NotifMessage{Message: "ok"}); err != nil {
		t.Fatalf("Unexpected error on first Notify: %v", err)
	}
	if err := ln.Notify(&models.NotifMessage{Message: "dropped-1"}); err == nil {
		t.Fatal("Expected error when local queue is full")
	}
	if err := ln.Notify(&models.NotifMessage{Message: "dropped-2"}); err == nil {
		t.Fatal("Expected error when local queue is full")
	}

	if got := ln.DroppedCount(); got != 2 {
		t.Fatalf("Expected DroppedCount() == 2, got %d", got)
	}
}

// -----------------------------------------------------------------------------

func TestRemoteNotifier_BufferFull_IncrementsDroppedCount(t *testing.T) {
	rn := &RemoteNotifier{
		notifChan: make(chan *models.NotifMessage, 1),
	}

	if err := rn.Notify(&models.NotifMessage{Message: "queued"}); err != nil {
		t.Fatalf("Expected first Notify into 1-slot buffer to succeed, got: %v", err)
	}
	if err := rn.Notify(&models.NotifMessage{Message: "overflow"}); err == nil {
		t.Fatal("Expected error when RemoteNotifier buffer is full")
	}
	if got := rn.DroppedCount(); got != 1 {
		t.Fatalf("Expected DroppedCount() == 1 on overflow, got %d", got)
	}
}

// -----------------------------------------------------------------------------

func TestLocalNotifier_ConcurrentNotifyUnbindAndChannelClose_NoPanic(t *testing.T) {
	ln := NewLocalNotifier()
	stop := make(chan struct{})
	var wg sync.WaitGroup

	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			msg := &models.NotifMessage{Message: "concurrent-alert", Level: "WARNING"}
			for {
				select {
				case <-stop:
					return
				default:
					_ = ln.Notify(msg)
				}
			}
		}()
	}

	for cycle := 0; cycle < 200; cycle++ {
		ch := make(chan *models.NotifMessage, 4)
		ln.SetQueue(ch)
		time.Sleep(50 * time.Microsecond)
		if cycle%2 == 0 {
			ln.SetQueue(nil)
		} else {
			_ = ln.Close()
		}
		// Immediately closing the caller-owned channel must never panic with "send on closed channel"
		close(ch)
	}

	close(stop)
	wg.Wait()
}

// -----------------------------------------------------------------------------

type blockingWriteCloser struct {
	unblock       chan struct{}
	started       chan struct{}
	startOnce     sync.Once
	closeOnce     sync.Once
	interruptible bool
	writeCount    atomic.Int64
}

func (b *blockingWriteCloser) Write(p []byte) (int, error) {
	b.writeCount.Add(1)
	b.startOnce.Do(func() {
		close(b.started)
	})
	<-b.unblock
	return 0, errors.New("connection closed")
}

func (b *blockingWriteCloser) Close() error {
	if b.interruptible {
		b.closeOnce.Do(func() {
			close(b.unblock)
		})
	}
	return nil
}

func TestRemoteNotifier_Close_BoundedTimeoutAndFastAbort(t *testing.T) {
	t.Run("InterruptibleConn_FastAbort", func(t *testing.T) {
		conn := &blockingWriteCloser{
			unblock:       make(chan struct{}),
			started:       make(chan struct{}),
			interruptible: true,
		}
		rn := newRemoteNotifierWithConn("test-abort", 32, func() io.WriteCloser { return conn })
		rn.SetDrainTimeout(40 * time.Millisecond)

		for i := 0; i < 20; i++ {
			if err := rn.Notify(&models.NotifMessage{Message: "queued", Level: "ERROR"}); err != nil {
				t.Fatalf("Notify %d failed: %v", i, err)
			}
		}
		<-conn.started

		err := rn.Close()
		if !errors.Is(err, ErrNotifierDrainTimeout) {
			t.Fatalf("Expected ErrNotifierDrainTimeout, got: %v", err)
		}
		if got := conn.writeCount.Load(); got != 1 {
			t.Fatalf("Expected only 1 in-flight Write before fast abort, got %d", got)
		}
		if got := rn.DroppedCount(); got != 19 {
			t.Fatalf("Expected 19 aborted notifications counted in DroppedCount(), got %d", got)
		}
	})

	t.Run("UninterruptibleConn_StalledBounded", func(t *testing.T) {
		conn := &blockingWriteCloser{
			unblock:       make(chan struct{}),
			started:       make(chan struct{}),
			interruptible: false,
		}
		rn := newRemoteNotifierWithConn("test-stalled", 8, func() io.WriteCloser { return conn })
		rn.SetDrainTimeout(40 * time.Millisecond)

		if err := rn.Notify(&models.NotifMessage{Message: "stuck", Level: "ERROR"}); err != nil {
			t.Fatalf("Notify failed: %v", err)
		}
		<-conn.started

		start := time.Now()
		err := rn.Close()
		elapsed := time.Since(start)
		close(conn.unblock)

		if !errors.Is(err, ErrNotifierWorkerStalled) {
			t.Fatalf("Expected ErrNotifierWorkerStalled, got: %v", err)
		}
		if elapsed > 350*time.Millisecond {
			t.Fatalf("Expected Close() to return promptly within <350ms, took %v", elapsed)
		}
	})
}

// -----------------------------------------------------------------------------

func TestRemoteNotifier_ThrottledDropAlert(t *testing.T) {
	rn := &RemoteNotifier{
		appName:   "notif-throttle-test",
		notifChan: make(chan *models.NotifMessage, 1),
	}
	rn.SetDropAlertInterval(80 * time.Millisecond)

	var calls atomic.Int32
	var lastWindow, lastTotal atomic.Uint64
	rn.SetOnDropAlert(func(droppedInWindow uint64, totalDropped uint64) {
		calls.Add(1)
		lastWindow.Store(droppedInWindow)
		lastTotal.Store(totalDropped)
	})

	// Fill single buffer slot
	if err := rn.Notify(&models.NotifMessage{Message: "slot-0"}); err != nil {
		t.Fatalf("First Notify failed: %v", err)
	}
	// Trigger 5 overflow drops within throttle window
	for i := 0; i < 5; i++ {
		if err := rn.Notify(&models.NotifMessage{Message: "overflow"}); !errors.Is(err, ErrNotifierBufferFull) {
			t.Fatalf("Expected ErrNotifierBufferFull, got: %v", err)
		}
	}
	if calls.Load() != 1 || lastTotal.Load() != 1 {
		t.Fatalf("Expected 1 throttled alert on initial burst, got calls=%d total=%d", calls.Load(), lastTotal.Load())
	}

	time.Sleep(100 * time.Millisecond)
	_ = rn.Notify(&models.NotifMessage{Message: "post-window"})
	if calls.Load() != 2 || lastWindow.Load() != 5 || lastTotal.Load() != 6 {
		t.Fatalf("Expected 2nd alert (window=5, total=6), got calls=%d window=%d total=%d", calls.Load(), lastWindow.Load(), lastTotal.Load())
	}
}
