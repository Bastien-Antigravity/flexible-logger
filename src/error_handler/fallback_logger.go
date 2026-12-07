package error_handler

// =============================================================================
// ESSENTIAL PROCESS: Isolated diagnostic fallback logger preventing infinite recursion when logger infrastructure fails.
//
// DATA FLOW:
//   1. Catches infrastructure errors from sinks, buffers, or network managers.
//   2. Formats internal error using TextSerializer into a LogEntry.
//   3. Writes emergency diagnostic message directly to os.Stderr.
//
// KEY PARAMETERS:
//   - loggerName: Subsystem or logger name reporting the failure.
//   - source: Internal process or method where error occurred.
//   - err: Root cause error instance.
//   - originalMsg: Original log message payload that failed delivery.
// =============================================================================

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/models"
	"github.com/Bastien-Antigravity/flexible-logger/src/serializers"
)

type reconnectThrottleState struct {
	lastEmitNano atomic.Int64
	suppressed   atomic.Uint64
}

var transientReconnectThrottles sync.Map

// -----------------------------------------------------------------------------
// ReportInternalError is the centralized way to report errors in the logger itself.
// It formats the error as a LogEntry to maintain consistency.
func ReportInternalError(loggerName string, source string, err error, originalMsg string) {
	serializer := serializers.NewTextSerializer()

	e := &models.LogEntry{
		Timestamp:  time.Now().UTC(),
		Level:      models.LevelError,
		LoggerName: loggerName,
		Message:    fmt.Sprintf("INTERNAL ERROR [%s]: %v (Original: %s)", source, err, originalMsg),
	}

	data, sErr := serializer.Serialize(e)
	if sErr != nil {
		// Absolute fallback if serialization also fails
		fmt.Fprintf(os.Stderr, "[%s] [ERROR] %s: INTERNAL ERROR [%s]: %v (Original: %s)\n",
			time.Now().UTC().Format(time.RFC3339), loggerName, source, err, originalMsg)
		return
	}

	os.Stderr.Write(data)
}

// -----------------------------------------------------------------------------

// ReportTransientReconnectWarning emits a rate-limited canonical WARNING to os.Stderr
// for recoverable cold-boot or background reconnect anomalies (e.g. log-server / notif-server
// starting after watchdog-agent), preventing unthrottled ERROR floods from burying root causes.
func ReportTransientReconnectWarning(loggerName string, source string, err error, window time.Duration) {
	if window <= 0 {
		window = 10 * time.Second
	}

	key := loggerName + "|" + source
	rawState, _ := transientReconnectThrottles.LoadOrStore(key, &reconnectThrottleState{})
	state := rawState.(*reconnectThrottleState)

	nowNano := time.Now().UTC().UnixNano()
	prevNano := state.lastEmitNano.Load()
	if prevNano != 0 && (nowNano-prevNano) < window.Nanoseconds() {
		state.suppressed.Add(1)
		return
	}
	if !state.lastEmitNano.CompareAndSwap(prevNano, nowNano) {
		state.suppressed.Add(1)
		return
	}

	suppressed := state.suppressed.Swap(0)
	msg := fmt.Sprintf("TRANSIENT RECONNECT [%s]: %v", source, err)
	if suppressed > 0 {
		msg = fmt.Sprintf("TRANSIENT RECONNECT [%s]: %v (suppressed %d repeats)", source, err, suppressed)
	}

	serializer := serializers.NewTextSerializer()
	e := &models.LogEntry{
		Timestamp:  time.Now().UTC(),
		Level:      models.LevelWarning,
		LoggerName: loggerName,
		Message:    msg,
	}

	data, sErr := serializer.Serialize(e)
	if sErr != nil {
		fmt.Fprintf(os.Stderr, "[%s] [WARNING] %s: %s\n",
			time.Now().UTC().Format(time.RFC3339), loggerName, msg)
		return
	}

	os.Stderr.Write(data)
}
