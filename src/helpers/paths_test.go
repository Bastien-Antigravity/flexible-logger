package helpers

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests validating config-first ResolveLogPath precedence, executable
// fallback derivation, segment sanitization, and directory creation.
//
// DATA FLOW:
//   1. Exercises explicit FilePath, LogDir, AppConfig local.<svc>.log_dir,
//      local.log_dir, LOG_DIR env, and toolbox utils.GetBaseDir() fallbacks.
//   2. Verifies .log extension, directory creation, and sanitization.
//
// KEY PARAMETERS:
//   - t: Testing harness.
// =============================================================================

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolbox_config "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/config"
)

// -----------------------------------------------------------------------------

func TestGetLogPath_ExecutableFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOG_DIR", dir)
	path := GetLogPath("")

	if !strings.HasSuffix(path, ".log") {
		t.Errorf("Expected path to end with .log, got %s", path)
	}

	logDir := filepath.Dir(path)
	if logDir != dir {
		t.Errorf("Expected log dir %s, got %s", dir, logDir)
	}
	if _, err := os.Stat(logDir); os.IsNotExist(err) {
		t.Errorf("Expected log directory %s to exist", logDir)
	}

	exePath, _ := os.Executable()
	exeName := filepath.Base(exePath)
	if ext := filepath.Ext(exeName); ext != "" {
		exeName = strings.TrimSuffix(exeName, ext)
	}
	if !strings.Contains(path, exeName) {
		t.Errorf("Expected path %s to contain executable name %s", path, exeName)
	}
}

// -----------------------------------------------------------------------------

func TestResolveLogPath_ConfigFirstPrecedence(t *testing.T) {
	base := t.TempDir()
	explicitFile := filepath.Join(base, "explicit-file", "custom.jsonl")
	explicitDir := filepath.Join(base, "explicit-dir")
	svcLocalDir := filepath.Join(base, "svc-local-dir")
	globalLocalDir := filepath.Join(base, "global-local-dir")
	envDir := filepath.Join(base, "env-dir")

	t.Setenv("LOG_DIR", envDir)

	acSvc := &toolbox_config.AppConfig{
		Local: map[string]interface{}{
			"log_dir": globalLocalDir,
			"order_router": map[string]interface{}{
				"log_dir": svcLocalDir,
			},
		},
	}

	// 1. Explicit FilePath takes top precedence
	got, err := ResolveLogPath("order-router", explicitFile, explicitDir, acSvc)
	if err != nil {
		t.Fatalf("ResolveLogPath explicitFile failed: %v", err)
	}
	if got != explicitFile {
		t.Fatalf("expected explicitFile %q, got %q", explicitFile, got)
	}

	// 2. Explicit LogDir overrides AppConfig and LOG_DIR
	got, err = ResolveLogPath("order-router", "", explicitDir, acSvc)
	if err != nil {
		t.Fatalf("ResolveLogPath explicitDir failed: %v", err)
	}
	if want := filepath.Join(explicitDir, "order-router.log"); got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}

	// 3. AppConfig local.<service>.log_dir (with '-' -> '_' lookup) overrides local.log_dir and LOG_DIR
	got, err = ResolveLogPath("order-router", "", "", acSvc)
	if err != nil {
		t.Fatalf("ResolveLogPath service local log_dir failed: %v", err)
	}
	if want := filepath.Join(svcLocalDir, "order-router.log"); got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}

	// 4. AppConfig local.log_dir overrides LOG_DIR when service-specific dir is absent
	got, err = ResolveLogPath("other-service", "", "", acSvc)
	if err != nil {
		t.Fatalf("ResolveLogPath global local log_dir failed: %v", err)
	}
	if want := filepath.Join(globalLocalDir, "other-service.log"); got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}

	// 5. LOG_DIR env applies when AppConfig has no local log_dir
	got, err = ResolveLogPath("env/svc", "", "", nil)
	if err != nil {
		t.Fatalf("ResolveLogPath LOG_DIR failed: %v", err)
	}
	if want := filepath.Join(envDir, "env_svc.log"); got != want {
		t.Fatalf("expected sanitized %q, got %q", want, got)
	}
}
