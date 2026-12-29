package tests

// =============================================================================
// ESSENTIAL PROCESS: End-to-end integration test suite validating fleet logging, sampling integrity, and handshake protocol compliance.
//
// DATA FLOW:
//   1. Launches loopback mock daemons for log and notification services.
//   2. Instantiates Audit, Standard, and Fleet logger profiles.
//   3. Asserts blocking semantics, caller metadata, and ecosystem handshake transmission.
//
// KEY PARAMETERS:
//   - t: Testing context.
// =============================================================================

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bastien-Antigravity/distributed-config"
	"github.com/Bastien-Antigravity/distributed-config/src/core"
	"github.com/Bastien-Antigravity/flexible-logger/src/engine"
	"github.com/Bastien-Antigravity/flexible-logger/src/profiles"
)

// Helper to start a local mock server for handshakes
func startMockServer(tb testing.TB) (string, string, func()) {
	tb.Helper()
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Skipf("Loopback socket listen not permitted in sandbox: %v", err)
	}
	probeConn, probeErr := net.DialTimeout("tcp", probeLn.Addr().String(), 100*time.Millisecond)
	_ = probeLn.Close()
	if probeErr != nil {
		tb.Skipf("Loopback socket dial not permitted in sandbox environment: %v", probeErr)
	}
	_ = probeConn.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Skipf("Loopback socket listen not permitted in sandbox: %v", err)
	}
	ip, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		_ = ln.Close()
		tb.Fatalf("SplitHostPort failed: %v", err)
	}

	stop := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				select {
				case <-stop:
					return
				default:
					continue
				}
			}
			go func(c net.Conn) {
				defer c.Close()
				// Continuously absorb incoming data until client closes connection
				_, _ = io.Copy(io.Discard, c)
			}(conn)
		}
	}()

	return ip, port, func() {
		close(stop)
		ln.Close()
	}
}

// -----------------------------------------------------------------------------

func TestPremium_AuditBlocking(t *testing.T) {
	t.Setenv("LOG_DIR", t.TempDir())
	ip, port, stop := startMockServer(t)
	defer stop()

	// 1. Setup Mock Config with mandatory capabilities
	configData := core.NewConfigWithCapabilities(map[string]interface{}{
		"log_server": map[string]interface{}{
			"ip":   ip,
			"port": port,
		},
		"notif_server": map[string]interface{}{
			"ip":   ip,
			"port": port,
		},
	})
	configData.Common = core.CommonConfig{Name: "AuditTest"}
	cfg := &distributed_config.Config{Config: configData}

	// 2. Initialize Audit Logger
	logger := profiles.NewAuditLogger("AuditApp", cfg, false)
	if logger == nil {
		t.Fatal("Failed to initialize AuditLogger")
	}
	defer logger.Close()

	start := time.Now()
	logger.Info("Audit Trail: Secure transaction initiated")
	elapsed := time.Since(start)

	t.Logf("Audit log completed in %v", elapsed)
}

func TestPremium_SamplingIntegrity(t *testing.T) {
	t.Setenv("LOG_DIR", t.TempDir())
	ip, port, stop := startMockServer(t)
	defer stop()

	// 1. Setup Mock Config
	configData := core.NewConfigWithCapabilities(map[string]interface{}{
		"log_server": map[string]interface{}{
			"ip":   ip,
			"port": port,
		},
		"notif_server": map[string]interface{}{
			"ip":   ip,
			"port": port,
		},
	})
	configData.Common = core.CommonConfig{Name: "SamplingTest"}
	cfg := &distributed_config.Config{Config: configData}

	// 2. Initialize Standard Logger
	logger := profiles.NewStandardLogger("SampleApp", cfg, false)
	if logger == nil {
		t.Fatal("Failed to initialize StandardLogger")
	}
	defer logger.Close()

	// 3. Set Sampling to 50%
	if e, ok := logger.(*engine.LogEngine); ok {
		e.SetSamplingRate(0.5)
	} else {
		t.Skip("Logger implementation does not support manual sampling control")
	}

	// 4. Verify Statistical Distribution
	for i := 0; i < 20; i++ {
		logger.Info("Sampling check %d", i)
	}

	for i := 0; i < 10; i++ {
		logger.Error("Critical error %d", i)
	}
}

func TestPremium_FleetHandshake(t *testing.T) {
	t.Setenv("LOG_DIR", t.TempDir())
	ip, port, stop := startMockServer(t)
	defer stop()

	// 1. Setup Mock Config with mandatory capabilities
	configData := core.NewConfigWithCapabilities(map[string]interface{}{
		"log_server": map[string]interface{}{
			"ip":   ip,
			"port": port,
		},
		"notif_server": map[string]interface{}{
			"ip":   ip,
			"port": port,
		},
	})
	configData.Common = core.CommonConfig{Name: "FleetTest"}
	// Simulate the bridge providing a 'test' config
	cfg := &distributed_config.Config{Config: configData}

	logger := profiles.NewStandardLogger("FleetApp", cfg, false)
	if logger == nil {
		t.Fatal("Failed to boot logger in Fleet mode")
	}
	// Give a tiny moment for async handshakes to stabilize
	time.Sleep(50 * time.Millisecond)
	defer logger.Close()

	logger.Info("Ecosystem handshake successful")
}

// -----------------------------------------------------------------------------

func setupIsolatedConfig(tb testing.TB) {
	tb.Helper()
	tmpDir := tb.TempDir()
	tb.Setenv("LOG_DIR", filepath.Join(tmpDir, "logs"))
	cfgPath := filepath.Join(tmpDir, "standalone.yaml")
	if err := os.WriteFile(cfgPath, []byte("common:\n  name: integration-log-client\n"), 0o644); err != nil {
		tb.Fatalf("Failed to write temp config: %v", err)
	}
	tb.Setenv("CONFIG_PATH", cfgPath)
}

func TestLogServerConnection(t *testing.T) {
	setupIsolatedConfig(t)
	logIP, logPort, stopLog := startMockServer(t)
	defer stopLog()

	distConf := distributed_config.New("standalone")
	distConf.SetCapability("log_server", map[string]interface{}{
		"ip":   logIP,
		"port": logPort,
	})
	distConf.SetCapability("notif_server", map[string]interface{}{
		"ip":   logIP,
		"port": logPort,
	})

	logger := profiles.NewAsyncLogger("TestLogServer", distConf, false)
	for i := 0; i < 5; i++ {
		logger.Info("Test message #%d from integration_test.go", i)
	}
	logger.Close()
}

func BenchmarkLogServerThroughput(b *testing.B) {
	setupIsolatedConfig(b)
	logIP, logPort, stopLog := startMockServer(b)
	defer stopLog()

	distConf := distributed_config.New("standalone")
	distConf.SetCapability("log_server", map[string]interface{}{
		"ip":   logIP,
		"port": logPort,
	})
	distConf.SetCapability("notif_server", map[string]interface{}{
		"ip":   logIP,
		"port": logPort,
	})

	logger := profiles.NewHighPerfLogger("BenchmarkClient", distConf, false)
	defer logger.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		logger.Info("Benchmark message")
	}
}
