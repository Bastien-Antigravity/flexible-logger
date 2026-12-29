package profiles

// =============================================================================
// ESSENTIAL PROCESS: Fully asynchronous non-blocking profile fanning out logs across async console, async rolling file, and async Cap'n Proto network sinks.
//
// DATA FLOW:
//   1. Wraps Console, File, and Network sinks in dedicated AsyncSink buffers via BuildLogger.
//   2. Combines destinations into MultiSink utilizing atomic reference counting for fan-out.
//   3. Ensures caller goroutines do not block on downstream file or socket I/O.
//
// KEY PARAMETERS:
//   - name: Microservice name.
//   - config: Distributed configuration provider.
//   - useLocalNotif: Notification routing flag.
// =============================================================================

import (
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"

	distributed_config "github.com/Bastien-Antigravity/distributed-config"
)

// -----------------------------------------------------------------------------
// NewAsyncLogger creates a fully asynchronous logger where every output destination
// is decoupled behind a bounded channel buffer:
// - Console output (Async, 1024 buffer)
// - Local rolling file (Async, 4096 buffer)
// - Network Cap'n Proto stream (Async, 8192 buffer)
// - Notifier (Local channel or Async RemoteNotifier)
func NewAsyncLogger(name string, config *distributed_config.Config, useLocalNotif bool) interfaces.Logger {
	return BuildLogger(ProfileSpec{
		Name:              name,
		ProfileLabel:      "AsyncLogger",
		Config:            config,
		Level:             models.LevelInfo,
		CollectCallerInfo: false,
		SamplingRate:      1.0,
		Console: ConsoleSpec{
			Enabled:     true,
			AsyncBuffer: 1024,
		},
		File: FileSpec{
			Enabled:         true,
			AsyncBuffer:     4096,
			WarnOnOpenError: true,
		},
		Network: NetworkSpec{
			Enabled:          true,
			AsyncBuffer:      8192,
			Strategy:         NetworkStrategyPerformance,
			WarnOnMissingCap: true,
		},
		UseLocalNotif:     useLocalNotif,
		EnableRemoteNotif: true,
	})
}
