package serializers

// =============================================================================
// ESSENTIAL PROCESS:
// Single-allocation fixed-width 8-column text serialization engine mirroring
// Rust log-server output format and watchdog-agent shipper column offsets.
//
// DATA FLOW:
//   1. Pre-allocates a single byte buffer sized to the entry payload.
//   2. Streams UTC timestamp and 7 fixed-width rune-padded columns directly
//      without fmt.Sprintf or []rune conversions.
//   3. Appends newline-escaped message, optional bracketed key=value metadata,
//      and trailing Unix LF.
//
// KEY PARAMETERS:
//   - TextSerializer: Stateless Serializer implementation.
//   - appendPaddedColumn: Zero-alloc ASCII/UTF-8 rune-width clamping & padding.
// =============================================================================

import (
	"strings"
	"unicode/utf8"

	"github.com/Bastien-Antigravity/flexible-logger/src/models"
)

const (
	rfc3339NanoFixed = "2006-01-02T15:04:05.000000000Z"
	spaces33         = "                                 "
)

// -----------------------------------------------------------------------------

// TextSerializer serializes logs to a human-readable fixed-width 8-column text format.
type TextSerializer struct{}

// -----------------------------------------------------------------------------

func NewTextSerializer() *TextSerializer {
	return &TextSerializer{}
}

// -----------------------------------------------------------------------------

func appendPaddedColumn(buf []byte, s string, width int) []byte {
	n := len(s)
	limit := n
	if limit > width {
		limit = width
	}
	ascii := true
	for i := 0; i < limit; i++ {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		if n <= width {
			buf = append(buf, s...)
			if pad := width - n; pad > 0 {
				buf = append(buf, spaces33[:pad]...)
			}
			return buf
		}
		return append(buf, s[:width]...)
	}

	runeCount := 0
	byteEnd := 0
	for byteEnd < n && runeCount < width {
		_, size := utf8.DecodeRuneInString(s[byteEnd:])
		byteEnd += size
		runeCount++
	}
	buf = append(buf, s[:byteEnd]...)
	if pad := width - runeCount; pad > 0 {
		buf = append(buf, spaces33[:pad]...)
	}
	return buf
}

// -----------------------------------------------------------------------------

func appendSanitizedMessage(buf []byte, msg string) []byte {
	if strings.IndexByte(msg, '\n') < 0 && strings.IndexByte(msg, '\r') < 0 {
		return append(buf, msg...)
	}
	start := 0
	for i := 0; i < len(msg); {
		switch msg[i] {
		case '\r':
			buf = append(buf, msg[start:i]...)
			if i+1 < len(msg) && msg[i+1] == '\n' {
				buf = append(buf, " | "...)
				i += 2
			} else {
				buf = append(buf, ' ')
				i++
			}
			start = i
		case '\n':
			buf = append(buf, msg[start:i]...)
			buf = append(buf, " | "...)
			i++
			start = i
		default:
			i++
		}
	}
	return append(buf, msg[start:]...)
}

// -----------------------------------------------------------------------------

func appendSanitizedStack(buf []byte, stack string) []byte {
	if strings.IndexByte(stack, '\n') < 0 {
		return append(buf, stack...)
	}
	start := 0
	for i := 0; i < len(stack); i++ {
		if stack[i] == '\n' {
			buf = append(buf, stack[start:i]...)
			buf = append(buf, " | "...)
			start = i + 1
		}
	}
	return append(buf, stack[start:]...)
}

// -----------------------------------------------------------------------------

func appendMetaField(buf []byte, hasMeta *bool, key, val string) []byte {
	if val == "" {
		return buf
	}
	if !*hasMeta {
		buf = append(buf, " [metadata: "...)
		*hasMeta = true
	} else {
		buf = append(buf, ' ')
	}
	buf = append(buf, key...)
	buf = append(buf, '=')
	return append(buf, val...)
}

// -----------------------------------------------------------------------------

func (s *TextSerializer) Serialize(entry *models.LogEntry) ([]byte, error) {
	// 1. Basic 8 columns (Fixed width) - Mirroring Rust log-server & watchdog-agent shipper format:
	// {:<33} {:<12} {:<22} {:<10} {:<20} {:<25} {:<6} {}
	estCap := 256 + len(entry.Message) + len(entry.Module) + len(entry.PathName) +
		len(entry.ProcessID) + len(entry.ProcessName) + len(entry.ThreadID) +
		len(entry.ThreadName) + len(entry.ServiceName) + len(entry.StackTrace)
	buf := make([]byte, 0, estCap)

	tsStart := len(buf)
	buf = entry.Timestamp.UTC().AppendFormat(buf, rfc3339NanoFixed)
	if tsLen := len(buf) - tsStart; tsLen < 33 {
		buf = append(buf, spaces33[:33-tsLen]...)
	}
	buf = append(buf, ' ')

	buf = appendPaddedColumn(buf, entry.Hostname, 12)
	buf = append(buf, ' ')
	buf = appendPaddedColumn(buf, entry.LoggerName, 22)
	buf = append(buf, ' ')
	buf = appendPaddedColumn(buf, entry.Level.String(), 10)
	buf = append(buf, ' ')
	buf = appendPaddedColumn(buf, entry.Filename, 20)
	buf = append(buf, ' ')
	buf = appendPaddedColumn(buf, entry.FunctionName, 25)
	buf = append(buf, ' ')
	buf = appendPaddedColumn(buf, entry.LineNumber, 6)
	buf = append(buf, ' ')
	buf = appendSanitizedMessage(buf, entry.Message)

	// 2. Extra metadata (key=value) streamed directly into buf
	hasMeta := false
	buf = appendMetaField(buf, &hasMeta, "mod", entry.Module)
	buf = appendMetaField(buf, &hasMeta, "path", entry.PathName)
	buf = appendMetaField(buf, &hasMeta, "pid", entry.ProcessID)
	buf = appendMetaField(buf, &hasMeta, "pname", entry.ProcessName)
	buf = appendMetaField(buf, &hasMeta, "tid", entry.ThreadID)
	buf = appendMetaField(buf, &hasMeta, "tname", entry.ThreadName)
	buf = appendMetaField(buf, &hasMeta, "svc", entry.ServiceName)

	if entry.StackTrace != "" {
		if !hasMeta {
			buf = append(buf, " [metadata: stack="...)
			hasMeta = true
		} else {
			buf = append(buf, " stack="...)
		}
		buf = appendSanitizedStack(buf, entry.StackTrace)
	}

	if hasMeta {
		buf = append(buf, ']')
	}

	buf = append(buf, '\n')
	return buf, nil
}
