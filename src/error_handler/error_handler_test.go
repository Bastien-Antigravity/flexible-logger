package error_handler

// =============================================================================
// ESSENTIAL PROCESS: Unit tests for internal error reporting and fallback stderr logging mechanisms.
//
// DATA FLOW:
//   1. Redirects and intercepts standard error stream.
//   2. Invokes ReportInternalError with simulated infrastructure faults.
//   3. Validates formatted fallback error message delivery.
//
// KEY PARAMETERS:
//   - t: Testing context.
//   - source: Component identifier where simulated error originated.
// =============================================================================

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReportInternalError_WritesToStderr(t *testing.T) {
	// Capture stderr
	old := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w

	ReportInternalError("TestLogger", "test-source", fmt.Errorf("simulated error"), "original message")

	w.Close()
	var buf bytes.Buffer
	io.Copy(&buf, r)
	os.Stderr = old

	output := buf.String()
	if !strings.Contains(output, "INTERNAL ERROR [test-source]: simulated error") {
		t.Errorf("Expected output to contain error message, got: %s", output)
	}
	if !strings.Contains(output, "Original: original message") {
		t.Errorf("Expected output to contain original message, got: %s", output)
	}
	if !strings.Contains(output, "TestLogger") {
		t.Errorf("Expected output to contain logger name, got: %s", output)
	}
}

func TestReportTransientReconnectWarning_ThrottlesBurstsAndEmitsWarningLevel(t *testing.T) {
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create stderr pipe: %v", err)
	}
	os.Stderr = w

	uniqueLogger := fmt.Sprintf("ThrottleTest-%d", time.Now().UTC().UnixNano())
	simErr := fmt.Errorf("no active connection: background reconnect in progress")
	for i := 0; i < 50; i++ {
		ReportTransientReconnectWarning(uniqueLogger, "AsyncSink.worker", simErr, 150*time.Millisecond)
	}
	time.Sleep(180 * time.Millisecond)
	ReportTransientReconnectWarning(uniqueLogger, "AsyncSink.worker", simErr, 150*time.Millisecond)

	_ = w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	os.Stderr = old

	output := buf.String()
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected exactly 2 throttled WARNING lines (initial + post-window summary), got %d:\n%s", len(lines), output)
	}
	if !strings.Contains(lines[0], "WARNING") || !strings.Contains(lines[0], "TRANSIENT RECONNECT [AsyncSink.worker]") {
		t.Fatalf("expected canonical WARNING transient reconnect line, got: %s", lines[0])
	}
	if !strings.Contains(lines[1], "suppressed 49 repeats") {
		t.Fatalf("expected second line to report 'suppressed 49 repeats', got: %s", lines[1])
	}
}

func TestReportInternalWarningAndCritical_CanonicalLevelsAndMetadata(t *testing.T) {
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create stderr pipe: %v", err)
	}
	os.Stderr = w

	ReportInternalWarning("DiagSvc", "BufferOverflow", "buffer saturated: 4 dropped")
	ReportInternalCritical("DiagSvc", "AuditFile.EmergencyFallback", fmt.Errorf("disk read-only"), "/tmp/emergency_audit.log")

	_ = w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	os.Stderr = old

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 canonical diagnostic lines, got %d:\n%s", len(lines), buf.String())
	}
	if !strings.Contains(lines[0], "WARNING") || !strings.Contains(lines[0], "INTERNAL WARNING [BufferOverflow]") || !strings.Contains(lines[0], "pid=") {
		t.Fatalf("expected canonical WARNING line with pid metadata, got: %s", lines[0])
	}
	if !strings.Contains(lines[1], "CRITICAL") || !strings.Contains(lines[1], "INTERNAL CRITICAL [AuditFile.EmergencyFallback]") || !strings.Contains(lines[1], "pid=") {
		t.Fatalf("expected canonical CRITICAL line with pid metadata, got: %s", lines[1])
	}
}
