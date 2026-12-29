package profiles

// =============================================================================
// ESSENTIAL PROCESS: Standard fleet logging profile balancing synchronous local file/console persistence with asynchronous remote network streaming.
//
// DATA FLOW:
//   1. Initializes synchronous Console and local File sinks.
//   2. Resolves log_server capability and attaches buffered AsyncSink.
//   3. Configures LogEngine with Info threshold and attaches RemoteNotifier.
//
// KEY PARAMETERS:
//   - name: Microservice name.
//   - config: Distributed configuration provider.
//   - useLocalNotif: Alert routing mode selector.
// =============================================================================

import (
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"

	distributed_config "github.com/Bastien-Antigravity/distributed-config"
)

// -----------------------------------------------------------------------------
// NewStandardLogger creates a standard logger with:
// - Console output (Sync)
// - Local file (Sync) - Path derived from executable or defaults
// - Network (Async) - Address from Config
// - Notif (Async) - Address from Config
func NewStandardLogger(name string, config *distributed_config.Config, useLocalNotif bool) interfaces.Logger {
	return BuildLogger(ProfileSpec{
		Name:              name,
		ProfileLabel:      "StandardLogger",
		Config:            config,
		Level:             models.LevelInfo,
		CollectCallerInfo: true,
		SamplingRate:      1.0,
		Console: ConsoleSpec{
			Enabled: true,
		},
		File: FileSpec{
			Enabled:         true,
			WarnOnOpenError: true,
		},
		Network: NetworkSpec{
			Enabled:          true,
			AsyncBuffer:      4096,
			Strategy:         NetworkStrategyPerformance,
			WarnOnMissingCap: true,
		},
		UseLocalNotif:     useLocalNotif,
		EnableRemoteNotif: true,
	})
}
