package profiles

// =============================================================================
// ESSENTIAL PROCESS: Audit logging profile enforcing synchronous fsync-backed local file persistence and blocking TCP stream delivery without sampling.
//
// DATA FLOW:
//   1. Initializes synchronous Console and fsync-enabled (SyncOnWrite) local RollingFileWriter sinks.
//   2. Connects to log-server in blocking mode (ModeIndefinite).
//   3. Wraps connection in synchronous WriterSink with Cap'n Proto serializer.
//   4. Combines destinations via BuildLogger with 100% sampling (1.0).
//
// KEY PARAMETERS:
//   - name: Service or component name.
//   - config: Distributed configuration carrying log_server coordinates.
//   - useLocalNotif: Boolean controlling local channel versus remote notification.
// =============================================================================

import (
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"

	distributed_config "github.com/Bastien-Antigravity/distributed-config"
)

// -----------------------------------------------------------------------------
// NewAuditLogger creates a synchronous logger for local crash-durable audit trails:
// - Console output (Sync)
// - Local file (Sync + fsync on every write, with /tmp/emergency_audit.log fallback)
// - Network (Sync / Blocking socket write with ModeIndefinite reconnects; note: one-way TCP stream without remote server-ACK)
// - Notif (Local or Async Remote)
func NewAuditLogger(name string, config *distributed_config.Config, useLocalNotif bool) interfaces.Logger {
	return BuildLogger(ProfileSpec{
		Name:              name,
		ProfileLabel:      "AuditLogger",
		Config:            config,
		Level:             models.LevelInfo,
		CollectCallerInfo: true,
		SamplingRate:      1.0,
		Console: ConsoleSpec{
			Enabled: true,
		},
		File: FileSpec{
			Enabled:           true,
			SyncOnWrite:       true,
			EmergencyFallback: true,
		},
		Network: NetworkSpec{
			Enabled:          true,
			Strategy:         NetworkStrategyCritical,
			BlockingConnect:  true,
			WarnOnMissingCap: true,
		},
		UseLocalNotif:       useLocalNotif,
		EnableRemoteNotif:   true,
		WarnMissingNotifCap: true,
	})
}
