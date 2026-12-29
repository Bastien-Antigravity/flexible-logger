package profiles

// =============================================================================
// ESSENTIAL PROCESS: Cloud-native logging profile emitting asynchronous JSON to stdout and rotating files for container log collectors.
//
// DATA FLOW:
//   1. Initializes asynchronous JSON sinks for stderr and local file.
//   2. Optionally connects to centralized log-server via Cap'n Proto.
//   3. Combines sinks using MultiSink for high throughput in Kubernetes pods.
//
// KEY PARAMETERS:
//   - name: Microservice name.
//   - config: Distributed configuration provider.
//   - useLocalNotif: Notification queue mode flag.
// =============================================================================

import (
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"

	distributed_config "github.com/Bastien-Antigravity/distributed-config"
)

// -----------------------------------------------------------------------------
// NewCloudLogger creates a logger optimized for containerized/cloud environments:
// - Console output (Async JSON) -> For Fluentd/Datadog/etc.
// - Local file (Async JSON)
// - Network (Async Capnp) -> For centralized Log Server
// - Notif (Async)
func NewCloudLogger(name string, config *distributed_config.Config, useLocalNotif bool) interfaces.Logger {
	return BuildLogger(ProfileSpec{
		Name:              name,
		ProfileLabel:      "CloudLogger",
		Config:            config,
		Level:             models.LevelInfo,
		CollectCallerInfo: true,
		SamplingRate:      1.0,
		Console: ConsoleSpec{
			Enabled:     true,
			AsyncBuffer: 2048,
			JSON:        true,
		},
		File: FileSpec{
			Enabled:     true,
			AsyncBuffer: 4096,
			JSON:        true,
		},
		Network: NetworkSpec{
			Enabled:     true,
			AsyncBuffer: 8192,
			Strategy:    NetworkStrategyCloud,
		},
		UseLocalNotif:     useLocalNotif,
		EnableRemoteNotif: true,
	})
}
