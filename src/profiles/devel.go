package profiles

// =============================================================================
// ESSENTIAL PROCESS: Development logging profile providing synchronous, human-readable console and local file output at Debug level.
//
// DATA FLOW:
//   1. Configures synchronous ConsoleSink with TextSerializer.
//   2. Configures synchronous local FileSink at resolved path.
//   3. Combines sinks in MultiSink with Debug severity threshold.
//
// KEY PARAMETERS:
//   - name: Application identifier.
//   - useLocalNotif: Notification routing flag.
// =============================================================================

import (
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
)

// -----------------------------------------------------------------------------
// NewDevelLogger creates a development logger with:
// - Console output (Sync)
// - Local file (Sync) - Path derived from executable or defaults
func NewDevelLogger(name string, useLocalNotif bool) interfaces.Logger {
	return BuildLogger(ProfileSpec{
		Name:              name,
		ProfileLabel:      "DevelLogger",
		Level:             models.LevelDebug,
		CollectCallerInfo: true,
		SamplingRate:      1.0,
		Console: ConsoleSpec{
			Enabled: true,
		},
		File: FileSpec{
			Enabled:         true,
			WarnOnOpenError: true,
		},
		UseLocalNotif: useLocalNotif,
	})
}
