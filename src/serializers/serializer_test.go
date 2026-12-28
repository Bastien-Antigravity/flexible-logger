package serializers

// =============================================================================
// ESSENTIAL PROCESS: Unit tests verifying text, JSON, and Cap'n Proto serialization parity and field integrity.
//
// DATA FLOW:
//   1. Encodes sample LogEntry using Text, JSON, and Cap'n Proto serializers.
//   2. Asserts format compliance, field roundtrips, and level enum fidelity.
//
// KEY PARAMETERS:
//   - t: Testing context.
// =============================================================================

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/models"

	logger_schema "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/schemas/logger"

	capnp "capnproto.org/go/capnp/v3"
)

func TestJSONSerializer(t *testing.T) {
	s := NewJSONSerializer()
	entry := &models.LogEntry{
		Timestamp:  time.Now().UTC(),
		Level:      models.LevelInfo,
		Message:    "test message",
		LoggerName: "test-logger",
		Filename:   "test.go",
		LineNumber: "42",
		ProcessID:  "123",
	}

	data, err := s.Serialize(entry)
	if err != nil {
		t.Fatalf("Failed to serialize: %v", err)
	}

	// Verify valid JSON
	var parsed map[string]interface{}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("Output is not valid JSON: %v", err)
	}

	// Verify key fields
	if parsed["message"] != "test message" {
		t.Errorf("Expected message 'test message', got '%v'", parsed["message"])
	}
	if parsed["loggerName"] != "test-logger" {
		t.Errorf("Expected loggerName 'test-logger', got '%v'", parsed["loggerName"])
	}
}

func TestTextSerializer(t *testing.T) {
	s := NewTextSerializer()
	entry := &models.LogEntry{
		Timestamp:  time.Now().UTC(),
		Level:      models.LevelInfo,
		Message:    "test message",
		LoggerName: "test-logger",
		Filename:   "test.go",
		LineNumber: "42",
		ProcessID:  "123",
	}

	data, err := s.Serialize(entry)
	if err != nil {
		t.Fatalf("Failed to serialize: %v", err)
	}

	str := string(data)
	// Format: Fixed-width 8 columns (timestamp host logger level file func line msg [metadata: ...])
	if !strings.Contains(str, "INFO") {
		t.Errorf("Expected level INFO, got %s", str)
	}
	if !strings.Contains(str, "pid=123") {
		t.Errorf("Expected PID metadata pid=123, got %s", str)
	}
	if !strings.Contains(str, "test.go") {
		t.Errorf("Expected filename test.go, got %s", str)
	}
	if !strings.Contains(str, "42") {
		t.Errorf("Expected line number 42, got %s", str)
	}
	if !strings.Contains(str, "test-logger") {
		t.Errorf("Expected logger name test-logger, got %s", str)
	}
	if !strings.Contains(str, "test message") {
		t.Errorf("Expected message test message, got %s", str)
	}
}

// -----------------------------------------------------------------------------

func TestTextSerializer_EscapesNewlines(t *testing.T) {
	s := NewTextSerializer()
	entry := &models.LogEntry{
		Timestamp:  time.Now().UTC(),
		Level:      models.LevelInfo,
		Message:    "line1\nline2\r\nline3",
		LoggerName: "test-logger",
	}

	data, err := s.Serialize(entry)
	if err != nil {
		t.Fatalf("Failed to serialize: %v", err)
	}

	str := string(data)
	trimmed := strings.TrimSuffix(str, "\n")
	if strings.ContainsAny(trimmed, "\r\n") {
		t.Fatalf("Expected serialized output to be a single line, got %q", str)
	}
	if !strings.Contains(trimmed, "line1 | line2 | line3") {
		t.Fatalf("Expected escaped message 'line1 | line2 | line3', got %q", str)
	}
}

func TestCapnpSerializer(t *testing.T) {
	s := NewCapnpSerializer()

	levels := []models.Level{
		models.LevelDebug,
		models.LevelStream,
		models.LevelInfo,
		models.LevelLogon,
		models.LevelLogout,
		models.LevelTrade,
		models.LevelSchedule,
		models.LevelReport,
		models.LevelWarning,
		models.LevelError,
		models.LevelCritical,
	}

	for _, l := range levels {
		entry := &models.LogEntry{
			Timestamp:    time.Now().UTC(),
			Level:        l,
			Message:      "test message " + l.String(),
			Hostname:     "host1",
			LoggerName:   "logger1",
			ProcessID:    "123",
			Filename:     "file.go",
			FunctionName: "main",
			LineNumber:   "10",
		}

		data, err := s.Serialize(entry)
		if err != nil {
			t.Fatalf("Level %v: Failed to serialize: %v", l, err)
		}

		// Deserialize and verify
		msg, err := capnp.UnmarshalPacked(data)
		if err != nil {
			t.Fatalf("Level %v: Failed to unmarshal packed: %v", l, err)
		}

		loggerMsg, err := logger_schema.ReadRootLoggerMsg(msg)
		if err != nil {
			t.Fatalf("Level %v: Failed to read root LoggerMsg: %v", l, err)
		}

		gotMsg, err := loggerMsg.Message_()
		if err != nil {
			t.Fatalf("Level %v: Failed to get message: %v", l, err)
		}
		if gotMsg != entry.Message {
			t.Errorf("Level %v: expected message '%s', got '%s'", l, entry.Message, gotMsg)
		}

		if got := loggerMsg.Level(); uint16(got) != uint16(l) {
			t.Errorf("Level %v: expected level enum %v, got %v", l, uint16(l), uint16(got))
		}

		gotHost, err := loggerMsg.Hostname()
		if err != nil {
			t.Fatalf("Level %v: Failed to get hostname: %v", l, err)
		}
		if gotHost != entry.Hostname {
			t.Errorf("Level %v: expected hostname '%s', got '%s'", l, entry.Hostname, gotHost)
		}
	}
}

func newBenchmarkEntry() *models.LogEntry {
	return &models.LogEntry{
		Timestamp:    time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
		Level:        models.LevelInfo,
		Message:      "benchmark payload for serializer allocation measurement",
		Hostname:     "gateway-01",
		LoggerName:   "order-router",
		ServiceName:  "order-router",
		ProcessID:    "4242",
		ProcessName:  "order-router",
		Filename:     "router.go",
		FunctionName: "Dispatch",
		LineNumber:   "128",
	}
}

func BenchmarkTextSerializer(b *testing.B) {
	s := NewTextSerializer()
	entry := newBenchmarkEntry()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Serialize(entry); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkJSONSerializer(b *testing.B) {
	s := NewJSONSerializer()
	entry := newBenchmarkEntry()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Serialize(entry); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCapnpSerializer(b *testing.B) {
	s := NewCapnpSerializer()
	entry := newBenchmarkEntry()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Serialize(entry); err != nil {
			b.Fatal(err)
		}
	}
}

func TestTextSerializer_WatchdogColumnAlignmentAndUTF8Truncation(t *testing.T) {
	s := NewTextSerializer()
	entry := &models.LogEntry{
		Timestamp:    time.Date(2026, 12, 28, 12, 34, 56, 789000000, time.UTC),
		Level:        models.LevelError,
		Hostname:     "gateway-01",
		LoggerName:   "order-router",
		Filename:     "router.go",
		FunctionName: "Dispatch",
		LineNumber:   "128",
		Message:      "failure\rdetail",
		ProcessID:    "4242",
		StackTrace:   "frame1\nframe2",
	}

	data, err := s.Serialize(entry)
	if err != nil {
		t.Fatalf("Serialize failed: %v", err)
	}
	line := strings.TrimSuffix(string(data), "\n")
	if len(line) < 135 {
		t.Fatalf("expected fixed-width line >= 135 bytes, got %d: %q", len(line), line)
	}

	// Verify exact watchdog-agent/src/shipper/parser.go fixed-width column offsets
	if got := strings.TrimSpace(line[0:33]); got != "2026-12-28T12:34:56.789000000Z" {
		t.Errorf("ts[0:33] = %q", got)
	}
	if got := strings.TrimSpace(line[34:46]); got != "gateway-01" {
		t.Errorf("host[34:46] = %q", got)
	}
	if got := strings.TrimSpace(line[47:69]); got != "order-router" {
		t.Errorf("logger[47:69] = %q", got)
	}
	if got := strings.TrimSpace(line[70:80]); got != "ERROR" {
		t.Errorf("level[70:80] = %q", got)
	}
	if got := strings.TrimSpace(line[81:101]); got != "router.go" {
		t.Errorf("file[81:101] = %q", got)
	}
	if got := strings.TrimSpace(line[102:127]); got != "Dispatch" {
		t.Errorf("func[102:127] = %q", got)
	}
	if got := strings.TrimSpace(line[128:134]); got != "128" {
		t.Errorf("line[128:134] = %q", got)
	}
	if got := line[135:]; got != "failure detail [metadata: pid=4242 stack=frame1 | frame2]" {
		t.Errorf("msg[135:] = %q", got)
	}

	// Verify multi-byte UTF-8 rune truncation & padding does not split UTF-8 code points
	utf8Entry := &models.LogEntry{
		Timestamp:  time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC),
		Level:      models.LevelWarning,
		Hostname:   "hôte-αβγδεζηθικ",
		LoggerName: "log-é",
		Message:    "utf8 ok",
	}
	utf8Data, err := s.Serialize(utf8Entry)
	if err != nil {
		t.Fatalf("UTF-8 Serialize failed: %v", err)
	}
	utf8Line := string(utf8Data)
	if !strings.Contains(utf8Line, "hôte-αβγδεζη ") {
		t.Errorf("expected 12-rune UTF-8 truncation 'hôte-αβγδεζη ', got: %q", utf8Line)
	}
	if !strings.Contains(utf8Line, "log-é                 ") {
		t.Errorf("expected 22-rune UTF-8 padded logger name, got: %q", utf8Line)
	}
}

func TestCapnpSerializer_LargePayloadOver64KBAndEmptyFields(t *testing.T) {
	s := NewCapnpSerializer()
	largeMsg := strings.Repeat("A", 131072) // 128 KB (> 64 KB)

	for iter := 0; iter < 4; iter++ {
		entry := &models.LogEntry{
			Timestamp:  time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC),
			Level:      models.LevelTrade,
			Hostname:   "node-large",
			LoggerName: "matcher",
			Message:    largeMsg,
		}
		data, err := s.Serialize(entry)
		if err != nil {
			t.Fatalf("iter %d: Serialize large payload failed: %v", iter, err)
		}

		msg, err := capnp.UnmarshalPacked(data)
		if err != nil {
			t.Fatalf("iter %d: UnmarshalPacked failed: %v", iter, err)
		}
		rec, err := logger_schema.ReadRootLoggerMsg(msg)
		if err != nil {
			t.Fatalf("iter %d: ReadRootLoggerMsg failed: %v", iter, err)
		}
		gotMsg, err := rec.Message_()
		if err != nil {
			t.Fatalf("iter %d: Message_() failed: %v", iter, err)
		}
		if len(gotMsg) != len(largeMsg) || gotMsg != largeMsg {
			t.Fatalf("iter %d: large payload mismatch (got len=%d, want %d)", iter, len(gotMsg), len(largeMsg))
		}
		if rec.HasModule() || rec.HasStackTrace() || rec.HasThreadId() {
			t.Fatalf("iter %d: expected empty optional fields to be elided (null text pointers)", iter)
		}
		if mod, err := rec.Module(); err != nil || mod != "" {
			t.Fatalf("iter %d: expected empty Module decode to '', got (%q, %v)", iter, mod, err)
		}
	}
}
