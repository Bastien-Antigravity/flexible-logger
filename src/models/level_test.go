package models

// =============================================================================
// ESSENTIAL PROCESS: Unit tests for Log Level stringification and string parsing.
//
// DATA FLOW:
//   1. Iterates through all 12 defined Level constants.
//   2. Asserts bidirectional fidelity of String() and ParseLevel().
//
// KEY PARAMETERS:
//   - t: Testing harness.
// =============================================================================

import "testing"

func TestLevel_String(t *testing.T) {
	tests := []struct {
		level    Level
		expected string
	}{
		{LevelDebug, "DEBUG"},
		{LevelStream, "STREAM"},
		{LevelInfo, "INFO"},
		{LevelLogon, "LOGON"},
		{LevelLogout, "LOGOUT"},
		{LevelTrade, "TRADE"},
		{LevelSchedule, "SCHEDULE"},
		{LevelReport, "REPORT"},
		{LevelWarning, "WARNING"},
		{LevelError, "ERROR"},
		{LevelCritical, "CRITICAL"},
		{LevelNotSet, "INFO"}, // Default behavior
	}

	for _, tt := range tests {
		if got := tt.level.String(); got != tt.expected {
			t.Errorf("%v.String() = %v, want %v", tt.level, got, tt.expected)
		}
	}
}

func TestParseLevel(t *testing.T) {
	tests := []struct {
		input    string
		expected Level
	}{
		{"DEBUG", LevelDebug},
		{"debug", LevelDebug},
		{"INFO", LevelInfo},
		{"warning", LevelWarning},
		{"ERROR", LevelError},
		{"UNKNOWN", LevelInfo}, // Default behavior
	}

	for _, tt := range tests {
		if got := ParseLevel(tt.input); got != tt.expected {
			t.Errorf("ParseLevel(%v) = %v, want %v", tt.input, got, tt.expected)
		}
	}
}

func TestParseLevelStrict(t *testing.T) {
	valid := []struct {
		input string
		want  Level
	}{
		{"NOTSET", LevelNotSet},
		{" debug ", LevelDebug},
		{"STREAM", LevelStream},
		{"INFO", LevelInfo},
		{"logon", LevelLogon},
		{"LOGOUT", LevelLogout},
		{"TRADE", LevelTrade},
		{"SCHEDULE", LevelSchedule},
		{"REPORT", LevelReport},
		{"WARNING", LevelWarning},
		{"ERROR", LevelError},
		{"CRITICAL", LevelCritical},
	}

	for _, tc := range valid {
		got, err := ParseLevelStrict(tc.input)
		if err != nil {
			t.Errorf("ParseLevelStrict(%q) unexpected error: %v", tc.input, err)
		}
		if got != tc.want {
			t.Errorf("ParseLevelStrict(%q) = %v, want %v", tc.input, got, tc.want)
		}
	}

	for _, bad := range []string{"", "WARN", "CRIT", "FATAL", "TRACE", "PANIC", "UNKNOWN"} {
		if _, err := ParseLevelStrict(bad); err == nil {
			t.Errorf("ParseLevelStrict(%q) expected error for non-canonical level, got nil", bad)
		}
	}
}
