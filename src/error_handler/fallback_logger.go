package error_handler

// =============================================================================
// ESSENTIAL PROCESS:
// Isolated diagnostic fallback logger preventing infinite recursion when logger
// infrastructure fails. Emits canonical 8-column TextSerializer entries directly
// to os.Stderr across WARNING (recoverable), ERROR (operation failed), and
// CRITICAL (fatal/unrecoverable fallback) levels with cached host/PID metadata.
// Boundary Failure Policy: Direct os.Stderr write; raw RFC3339 fallback if
// serialization fails; never panics or calls os.Exit.
//
// DATA FLOW:
//   1. Catches infrastructure anomalies from sinks, buffers, builders, or network managers.
//   2. Enriches a fallback LogEntry with UTC timestamp and cached Hostname/PID/ProcessName.
//   3. Serializes via shared TextSerializer and writes directly to os.Stderr.
//
// KEY PARAMETERS:
//   - loggerName: Subsystem or logger name reporting the failure.
//   - source: Internal process or method where the diagnostic originated.
//   - err: Root cause error instance.
//   - originalMsg: Optional context or original log payload that failed delivery.
// =============================================================================

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/models"
	"github.com/Bastien-Antigravity/flexible-logger/src/serializers"

	toolbox_utils "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/utils"
)

type reconnectThrottleState struct {
	lastEmitNano atomic.Int64
	suppressed   atomic.Uint64
}

var (
	transientReconnectThrottles sync.Map
	fallbackSerializer          = serializers.NewTextSerializer()
	cachedHostname              = toolbox_utils.GetHostname()
	cachedPID                   = strconv.Itoa(os.Getpid())
	cachedProcName              = filepath.Base(os.Args[0])
)

// -----------------------------------------------------------------------------

func emitDiagnostic(level models.Level, loggerName string, msg string) {
	e := &models.LogEntry{
		Timestamp:   time.Now().UTC(),
		Level:       level,
		Hostname:    cachedHostname,
		LoggerName:  loggerName,
		ProcessID:   cachedPID,
		ProcessName: cachedProcName,
		Message:     msg,
	}

	data, sErr := fallbackSerializer.Serialize(e)
	if sErr != nil {
		fmt.Fprintf(os.Stderr, "[%s] [%s] %s: %s\n",
			e.Timestamp.Format(time.RFC3339), level.String(), loggerName, msg)
		return
	}

	_, _ = os.Stderr.Write(data)
}

// -----------------------------------------------------------------------------

// ReportInternalWarning emits a canonical WARNING (level 9) diagnostic line to os.Stderr
// for recoverable anomalies (e.g., buffer saturation drops, missing optional capabilities,
// or non-audit sink fallback).
func ReportInternalWarning(loggerName string, source string, msg string) {
	emitDiagnostic(models.LevelWarning, loggerName, fmt.Sprintf("INTERNAL WARNING [%s]: %s", source, msg))
}

// -----------------------------------------------------------------------------

// ReportInternalError emits a canonical ERROR (level 10) diagnostic line to os.Stderr
// for genuine internal operation failures (e.g., file I/O, rotation, flush, or close errors).
func ReportInternalError(loggerName string, source string, err error, originalMsg string) {
	msg := fmt.Sprintf("INTERNAL ERROR [%s]: %v", source, err)
	if originalMsg != "" {
		msg = fmt.Sprintf("INTERNAL ERROR [%s]: %v (Original: %s)", source, err, originalMsg)
	}
	emitDiagnostic(models.LevelError, loggerName, msg)
}

// -----------------------------------------------------------------------------

// ReportInternalCritical emits a canonical CRITICAL (level 11) diagnostic line to os.Stderr
// when a critical subsystem (such as both primary and emergency audit logs) cannot continue.
func ReportInternalCritical(loggerName string, source string, err error, originalMsg string) {
	msg := fmt.Sprintf("INTERNAL CRITICAL [%s]: %v", source, err)
	if originalMsg != "" {
		msg = fmt.Sprintf("INTERNAL CRITICAL [%s]: %v (Original: %s)", source, err, originalMsg)
	}
	emitDiagnostic(models.LevelCritical, loggerName, msg)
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

	emitDiagnostic(models.LevelWarning, loggerName, msg)
}
