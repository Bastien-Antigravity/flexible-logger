package profiles

// =============================================================================
// ESSENTIAL PROCESS: High-performance logging profile designed for ultra-low latency via non-blocking asynchronous Cap'n Proto network streaming.
//
// DATA FLOW:
//   1. Connects to central log-server using non-blocking connection mode.
//   2. Wraps socket in 16,384-capacity AsyncSink with CapnpSerializer.
//   3. Bypasses disk I/O entirely to deliver maximum throughput.
//
// KEY PARAMETERS:
//   - name: Microservice name.
//   - config: Distributed configuration provider.
//   - useLocalNotif: Alert dispatching selector.
// =============================================================================

import (
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"

	distributed_config "github.com/Bastien-Antigravity/distributed-config"
)

// -----------------------------------------------------------------------------
// NewHighPerfLogger creates a high performance logger with:
// - Network (Async Cap'n Proto over SafeSocket TCP, 16384 buffer; falls back to console if unconfigured)
// - Notif (Async)
func NewHighPerfLogger(name string, config *distributed_config.Config, useLocalNotif bool) interfaces.Logger {
	return BuildLogger(ProfileSpec{
		Name:              name,
		ProfileLabel:      "HighPerfLogger",
		Config:            config,
		Level:             models.LevelInfo,
		CollectCallerInfo: false,
		SamplingRate:      1.0,
		Console: ConsoleSpec{
			FallbackOnly: true,
		},
		Network: NetworkSpec{
			Enabled:     true,
			AsyncBuffer: 16384,
			Strategy:    NetworkStrategyPerformance,
		},
		UseLocalNotif:     useLocalNotif,
		EnableRemoteNotif: true,
	})
}
