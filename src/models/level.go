package models

// =============================================================================
// ESSENTIAL PROCESS:
// Ecosystem log severity level enumeration and parsing routines (canonical
// 12-level Source of Truth: NOTSET=0 through CRITICAL=11).
//
// DATA FLOW:
//   1. Defines 12 canonical log severity level constants from LevelNotSet to LevelCritical.
//   2. Provides Level.String() representation.
//   3. Parses string tokens strictly (ParseLevelStrict) or with hot-reload fallback (ParseLevel).
//
// KEY PARAMETERS:
//   - Level: Byte-sized severity enumeration.
// =============================================================================

import (
	"fmt"
	"strings"
)

// -----------------------------------------------------------------------------
// Level defines log levels
type Level uint8

// -----------------------------------------------------------------------------
const (
	LevelNotSet   Level = 0
	LevelDebug    Level = 1
	LevelStream   Level = 2
	LevelInfo     Level = 3
	LevelLogon    Level = 4
	LevelLogout   Level = 5
	LevelTrade    Level = 6
	LevelSchedule Level = 7
	LevelReport   Level = 8
	LevelWarning  Level = 9
	LevelError    Level = 10
	LevelCritical Level = 11
)

// -----------------------------------------------------------------------------
func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelStream:
		return "STREAM"
	case LevelInfo:
		return "INFO"
	case LevelLogon:
		return "LOGON"
	case LevelLogout:
		return "LOGOUT"
	case LevelTrade:
		return "TRADE"
	case LevelSchedule:
		return "SCHEDULE"
	case LevelReport:
		return "REPORT"
	case LevelWarning:
		return "WARNING"
	case LevelError:
		return "ERROR"
	case LevelCritical:
		return "CRITICAL"
	default:
		return "INFO"
	}
}

// -----------------------------------------------------------------------------
// ParseLevelStrict parses a canonical level token and returns an error for unknown values.
func ParseLevelStrict(s string) (Level, error) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "NOTSET":
		return LevelNotSet, nil
	case "DEBUG":
		return LevelDebug, nil
	case "STREAM":
		return LevelStream, nil
	case "INFO":
		return LevelInfo, nil
	case "LOGON":
		return LevelLogon, nil
	case "LOGOUT":
		return LevelLogout, nil
	case "TRADE":
		return LevelTrade, nil
	case "SCHEDULE":
		return LevelSchedule, nil
	case "REPORT":
		return LevelReport, nil
	case "WARNING":
		return LevelWarning, nil
	case "ERROR":
		return LevelError, nil
	case "CRITICAL":
		return LevelCritical, nil
	default:
		return LevelNotSet, fmt.Errorf("invalid canonical log level %q", s)
	}
}

// -----------------------------------------------------------------------------
// ParseLevel parses a level token for live hot-reload paths, defaulting to LevelInfo
// on unrecognized or NOTSET tokens.
func ParseLevel(s string) Level {
	lvl, err := ParseLevelStrict(s)
	if err != nil || lvl == LevelNotSet {
		return LevelInfo
	}
	return lvl
}
