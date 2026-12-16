// -----------------------------------------------------------------------------
// ESSENTIAL PROCESS:
// Handles LogEntry pool acquisition, caller stack introspection, sampling,
// sink write error filtering, and warning/error notifier dispatch for LogEngine.
//
// DATA FLOW:
// 1. Evaluates level threshold and statistical sampling ratio.
// 2. Acquires a pooled LogEntry and populates process and runtime caller metadata.
// 3. Dispatches the populated entry to the configured Sink and optional Notifier.
//
// KEY PARAMETERS:
// - level: Canonical log level evaluated against LogEngine threshold and sampling.
// - e: Pooled *models.LogEntry dispatched to Sink.Write.
// -----------------------------------------------------------------------------

package engine

import (
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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
	if errors.Is(err, sink.ErrBufferFull) {
		return true
	}
	const prefix = "multisink write errors: "
	msg := err.Error()
	if !strings.HasPrefix(msg, prefix) {
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(msg, prefix), "; ") {
		if part != sink.ErrBufferFull.Error() {
			return false
		}
	}
	return true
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
			case errors.Is(err, notifier.ErrNoLocalQueue) || err.Error() == notifier.ErrNoLocalQueue.Error():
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

	msg := fmt.Sprintf(format, args...)
	e := l.getEntry(level, msg)
	l.dispatchEntry(e, level, msg)
}
