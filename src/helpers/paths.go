package helpers

// =============================================================================
// ESSENTIAL PROCESS:
// Config-first cross-platform log directory resolution and file path discovery.
// Delegates base-directory discovery to microservice-toolbox/go/pkg/utils.
// Boundary Failure Policy: Fail-Fast error when neither service name nor
// executable basename can be resolved, or when log directory creation fails.
//
// DATA FLOW:
//   1. Resolves explicit file path or directory overrides on the cold path.
//   2. Falls back to AppConfig local.<service>.log_dir / local.log_dir, then
//      LOG_DIR environment override, then toolbox utils.GetBaseDir()/logs.
//   3. Ensures log directory exists and returns canonical .log file path.
//
// KEY PARAMETERS:
//   - name: Component or application name determining log filename stem.
//   - explicitFilePath / explicitLogDir: Optional FileSpec overrides.
//   - ac: Optional validated *toolbox_config.AppConfig for local.log_dir lookup.
// =============================================================================

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	toolbox_config "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/config"
	toolbox_utils "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/utils"
)

// -----------------------------------------------------------------------------

func sanitizeServiceSegment(raw string) string {
	cleaned := strings.ReplaceAll(raw, "/", "_")
	return strings.ReplaceAll(cleaned, "\\", "_")
}

// -----------------------------------------------------------------------------

func resolveAppConfigLogDir(ac *toolbox_config.AppConfig, serviceKey string) string {
	if ac == nil {
		return ""
	}
	if key := strings.TrimSpace(serviceKey); key != "" {
		candidates := []string{key + ".log_dir"}
		if under := strings.ReplaceAll(key, "-", "_"); under != key {
			candidates = append(candidates, under+".log_dir")
		}
		if dash := strings.ReplaceAll(key, "_", "-"); dash != key {
			candidates = append(candidates, dash+".log_dir")
		}
		for _, cand := range candidates {
			if dir := strings.TrimSpace(ac.GetLocalString(cand)); dir != "" {
				return dir
			}
		}
	}
	return strings.TrimSpace(ac.GetLocalString("log_dir"))
}

// -----------------------------------------------------------------------------

func resolveEffectiveName(name string) (string, error) {
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		return sanitizeServiceSegment(trimmed), nil
	}
	exePath, err := os.Executable()
	if err != nil {
		return "", errors.New("log service name is empty and executable path could not be resolved")
	}
	exeName := filepath.Base(exePath)
	if ext := filepath.Ext(exeName); ext != "" {
		exeName = strings.TrimSuffix(exeName, ext)
	}
	exeName = strings.TrimSpace(exeName)
	if exeName == "" || exeName == "." || exeName == string(filepath.Separator) {
		return "", errors.New("log service name is empty and executable name could not be resolved")
	}
	return sanitizeServiceSegment(exeName), nil
}

// -----------------------------------------------------------------------------

// ResolveLogPath resolves the canonical log file path using strict config-first precedence:
// 1. explicitFilePath (full file path override from FileSpec.FilePath)
// 2. explicitLogDir (directory override from FileSpec.LogDir)
// 3. AppConfig local.<service>.log_dir / local.log_dir
// 4. LOG_DIR environment variable (container volume & polyglot FFI test isolation)
// 5. filepath.Join(microservice-toolbox/utils.GetBaseDir(), "logs")
func ResolveLogPath(name, explicitFilePath, explicitLogDir string, ac *toolbox_config.AppConfig) (string, error) {
	if fp := strings.TrimSpace(explicitFilePath); fp != "" {
		cleaned := filepath.Clean(fp)
		if err := os.MkdirAll(filepath.Dir(cleaned), 0o755); err != nil {
			return "", err
		}
		return cleaned, nil
	}

	safeName, err := resolveEffectiveName(name)
	if err != nil {
		return "", err
	}

	logDir := strings.TrimSpace(explicitLogDir)
	if logDir == "" {
		logDir = resolveAppConfigLogDir(ac, safeName)
	}
	if logDir == "" {
		logDir = strings.TrimSpace(os.Getenv("LOG_DIR"))
	}
	if logDir == "" {
		logDir = filepath.Join(toolbox_utils.GetBaseDir(), "logs")
	}

	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return "", err
	}

	return filepath.Join(logDir, safeName+".log"), nil
}

// -----------------------------------------------------------------------------

// GetLogPath returns the log file path for name using default config-free resolution.
// If name is empty, it derives the filename stem from the running executable.
func GetLogPath(name string) string {
	path, err := ResolveLogPath(name, "", "", nil)
	if err != nil {
		return ""
	}
	return path
}
