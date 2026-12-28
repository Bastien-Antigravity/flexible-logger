package serializers

// =============================================================================
// ESSENTIAL PROCESS:
// Binary serialization engine mapping LogEntry structures to canonical SSoT
// Cap'n Proto LoggerMsg wire format with pooled arena recycling and empty-field
// pointer elision.
//
// DATA FLOW:
//   1. Ingests LogEntry model instance.
//   2. Borrows single-segment Cap'n Proto arena via SingleSegment(nil) and
//      recycles it via deferred msg.Release().
//   3. Maps severity enum, UTC timestamp, and non-empty text fields to LoggerMsg.
//   4. Marshals message to packed byte slice for SafeSocket transmission.
//
// KEY PARAMETERS:
//   - CapnpSerializer: Stateless Serializer implementation.
//   - mapLevel: Canonical 12-level enum converter.
// =============================================================================

import (
	"github.com/Bastien-Antigravity/flexible-logger/src/models"

	logger_schema "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/schemas/logger"

	capnp "capnproto.org/go/capnp/v3"
)

// -----------------------------------------------------------------------------

// CapnpSerializer implements the Serializer interface using the canonical SSoT LoggerMsg schema.
type CapnpSerializer struct{}

// -----------------------------------------------------------------------------

func NewCapnpSerializer() *CapnpSerializer {
	return &CapnpSerializer{}
}

// -----------------------------------------------------------------------------

// Serialize converts LogEntry to packed bytes using the canonical LoggerMsg Cap'n Proto schema.
func (s *CapnpSerializer) Serialize(entry *models.LogEntry) ([]byte, error) {
	msg, seg, err := capnp.NewMessage(capnp.SingleSegment(nil))
	if err != nil {
		return nil, err
	}
	defer msg.Release()

	loggerMsg, err := logger_schema.NewRootLoggerMsg(seg)
	if err != nil {
		return nil, err
	}

	// @0 Timestamp (Text) - fixed-width UTC nanoseconds
	_ = loggerMsg.SetTimestamp(entry.Timestamp.UTC().Format(rfc3339NanoFixed))

	// @4 Level (Enum)
	loggerMsg.SetLevel(mapLevel(entry.Level))

	// Populate only non-empty text pointers so Cap'n Proto leaves null pointers
	// (decoded as "" with zero allocation by Rust log-server and Go readers).
	if entry.Hostname != "" {
		_ = loggerMsg.SetHostname(entry.Hostname)
	}
	if entry.LoggerName != "" {
		_ = loggerMsg.SetLoggerName(entry.LoggerName)
	}
	if entry.Module != "" {
		_ = loggerMsg.SetModule(entry.Module)
	}
	if entry.Filename != "" {
		_ = loggerMsg.SetFilename(entry.Filename)
	}
	if entry.FunctionName != "" {
		_ = loggerMsg.SetFunctionName(entry.FunctionName)
	}
	if entry.LineNumber != "" {
		_ = loggerMsg.SetLineNumber(entry.LineNumber)
	}
	if entry.Message != "" {
		_ = loggerMsg.SetMessage_(entry.Message)
	}
	if entry.PathName != "" {
		_ = loggerMsg.SetPathName(entry.PathName)
	}
	if entry.ProcessID != "" {
		_ = loggerMsg.SetProcessId(entry.ProcessID)
	}
	if entry.ProcessName != "" {
		_ = loggerMsg.SetProcessName(entry.ProcessName)
	}
	if entry.ThreadID != "" {
		_ = loggerMsg.SetThreadId(entry.ThreadID)
	}
	if entry.ThreadName != "" {
		_ = loggerMsg.SetThreadName(entry.ThreadName)
	}
	if entry.ServiceName != "" {
		_ = loggerMsg.SetServiceName(entry.ServiceName)
	}
	if entry.StackTrace != "" {
		_ = loggerMsg.SetStackTrace(entry.StackTrace)
	}

	return msg.MarshalPacked()
}

// -----------------------------------------------------------------------------

func mapLevel(l models.Level) logger_schema.Level {
	switch l {
	case models.LevelDebug:
		return logger_schema.Level_debug
	case models.LevelStream:
		return logger_schema.Level_stream
	case models.LevelInfo:
		return logger_schema.Level_info
	case models.LevelLogon:
		return logger_schema.Level_logon
	case models.LevelLogout:
		return logger_schema.Level_logout
	case models.LevelTrade:
		return logger_schema.Level_trade
	case models.LevelSchedule:
		return logger_schema.Level_schedule
	case models.LevelReport:
		return logger_schema.Level_report
	case models.LevelWarning:
		return logger_schema.Level_warning
	case models.LevelError:
		return logger_schema.Level_error
	case models.LevelCritical:
		return logger_schema.Level_critical
	default:
		return logger_schema.Level_notset
	}
}
