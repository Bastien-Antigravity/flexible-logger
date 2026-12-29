package profiles

// =============================================================================
// ESSENTIAL PROCESS: Minimalist logging profile buffering asynchronous text output to console without file or network overhead.
//
// DATA FLOW:
//   1. Initializes ConsoleSink wrapped in lightweight AsyncSink.
//   2. Binds LogEngine with Info severity threshold.
//   3. Provides zero-dependency logger for lightweight CLI tools.
//
// KEY PARAMETERS:
//   - name: CLI or utility identifier.
//   - useLocalNotif: Alert queue selector.
// =============================================================================

import (
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
)

// -----------------------------------------------------------------------------
// NewMinimalLogger creates a minimal logger with:
// - Console output (Async, 1024 buffer)
func NewMinimalLogger(name string, useLocalNotif bool) interfaces.Logger {
	return BuildLogger(ProfileSpec{
		Name:              name,
		ProfileLabel:      "MinimalLogger",
		Level:             models.LevelInfo,
		CollectCallerInfo: false,
		SamplingRate:      1.0,
		Console: ConsoleSpec{
			Enabled:     true,
			AsyncBuffer: 1024,
		},
		UseLocalNotif: useLocalNotif,
	})
}
