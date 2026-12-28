// -----------------------------------------------------------------------------
// ESSENTIAL PROCESS:
// Handles LogEntry pool acquisition, caller stack introspection, lock-free
// sampling, zero-alloc 0-arg/"%s" message formatting, structured sink write
// error filtering, and warning/error/critical notifier dispatch for LogEngine.
//
// DATA FLOW:
// 1. Evaluates atomic level threshold and lock-free math/rand/v2 sampling ratio.
// 2. Formats message via zero-alloc fast-path for 0-arg and "%s" calls.
// 3. Acquires a pooled LogEntry and populates process and runtime caller metadata.
// 4. Dispatches entry to configured Sink and optional Notifier.
//
// KEY PARAMETERS:
// - level: Canonical log level evaluated against LogEngine threshold and sampling.
// - e: Pooled *models.LogEntry dispatched to Sink.Write.
// -----------------------------------------------------------------------------

package engine

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/error_handler"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
	"github.com/Bastien-Antigravity/flexible-logger/src/notifier"
	"github.com/Bastien-Antigravity/flexible-logger/src/sink"
)

// -----------------------------------------------------------------------------

func (l *LogEngine) getProcessIDStr() string {
	if l.ProcessIDStr != "" {
		return l.ProcessIDStr
	}
	if l.ProcessID != 0 {
		return strconv.Itoa(l.ProcessID)
	}
	return "0"
}

// -----------------------------------------------------------------------------

func formatLogMessage(format string, args ...any) string {
	if len(args) == 0 {
		return format
	}
	if len(args) == 1 && format == "%s" {
		if s, ok := args[0].(string); ok {
			return s
		}
	}
	return fmt.Sprintf(format, args...)
}

// -----------------------------------------------------------------------------

func (l *LogEngine) getEntry(level models.Level, msg string) *models.LogEntry {
	e := models.EntryPool.Get().(*models.LogEntry)
	e.Reset()
	e.Timestamp = time.Now().UTC()
	e.Level = level
	e.Message = msg
	e.LoggerName = l.Name
	e.Hostname = l.Hostname
	e.ServiceName = l.ServiceName

	e.ProcessID = l.getProcessIDStr()
	e.ProcessName = l.ProcessName

	if l.CollectCallerInfo || level >= models.LevelError {
		pc, file, line, ok := runtime.Caller(3 + l.getCallerSkip())
		if ok {
			e.Filename = filepath.Base(file)
			e.LineNumber = strconv.Itoa(line)
			if fn := runtime.FuncForPC(pc); fn != nil {
				e.FunctionName = filepath.Base(fn.Name())
			}
			e.PathName = file
		}
	} else {
		e.Filename = "source-context"
		e.LineNumber = "0"
		e.FunctionName = "runtime-caller-skipped"
	}

	return e
}

// -----------------------------------------------------------------------------

func isOnlyBufferFullErr(err error) bool {
	if err == nil {
		return false
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		children := multi.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !isOnlyBufferFullErr(child) {
				return false
			}
		}
		return true
	}
	return errors.Is(err, sink.ErrBufferFull)
}

// -----------------------------------------------------------------------------

func (l *LogEngine) dispatchEntry(e *models.LogEntry, level models.Level, msg string) {
	if err := l.Sink.Write(e); err != nil && !isOnlyBufferFullErr(err) {
		error_handler.ReportInternalError(l.Name, "sink", err, msg)
	}

	if l.Notifier != nil && level >= models.LevelWarning {
		n := &models.NotifMessage{
			Message: msg,
			Level:   level.String(),
		}
		if err := l.Notifier.Notify(n); err != nil {
			switch {
			case errors.Is(err, notifier.ErrNoLocalQueue):
				// Expected when local queue has not been bound yet
			case errors.Is(err, notifier.ErrNotifierBufferFull):
				error_handler.ReportTransientReconnectWarning(l.Name, "notifier.BufferOverflow", err, 10*time.Second)
			default:
				error_handler.ReportInternalError(l.Name, "notifier", err, msg)
			}
		}
	}
}

// -----------------------------------------------------------------------------

func (l *LogEngine) logInternal(level models.Level, format string, args ...any) {
	if level < l.GetLevel() {
		return
	}

	rate := l.getSamplingRate()
	if rate > 0 && rate < 1.0 && level < models.LevelWarning {
		if rand.Float64() > rate {
			return
		}
	}

	msg := formatLogMessage(format, args...)
	e := l.getEntry(level, msg)
	l.dispatchEntry(e, level, msg)
}
