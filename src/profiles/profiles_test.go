package profiles

// =============================================================================
// ESSENTIAL PROCESS: Integration tests validating all 8 logger profiles, mock TCP handshakes, and local notification delivery.
//
// DATA FLOW:
//   1. Spawns loopback mock servers.
//   2. Instantiates Minimal, Devel, Audit, Standard, and Notif profiles.
//   3. Asserts non-blocking throughput, blocking audit semantics, and alert delivery.
//
// KEY PARAMETERS:
//   - t: Testing harness.
// =============================================================================

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bastien-Antigravity/distributed-config"
	"github.com/Bastien-Antigravity/distributed-config/src/core"
	"github.com/Bastien-Antigravity/flexible-logger/src/engine"
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
	toolbox_config "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/config"
	toolbox_connectivity "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/connectivity"
	capnp_logger "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/schemas/logger"
	safesocket "github.com/Bastien-Antigravity/safe-socket"

	capnp "capnproto.org/go/capnp/v3"
)

// probeLoopback verifies if loopback socket listening and dialing are permitted
// in the test execution environment without polluting any test listener's backlog.
func probeLoopback(t *testing.T) {
	t.Helper()
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("Loopback socket listen not permitted in sandbox: %v", err)
	}
	defer probeLn.Close()

	probeConn, probeErr := net.DialTimeout("tcp", probeLn.Addr().String(), 100*time.Millisecond)
	if probeErr != nil {
		t.Skipf("Loopback socket dial not permitted in sandbox environment: %v", probeErr)
	}
	probeConn.Close()
}

// TestAllProfiles verifies that all 8 logger profiles boot cleanly (including nil config) and log without panicking.
func TestAllProfiles(t *testing.T) {
	t.Setenv("LOG_DIR", t.TempDir())

	tests := []struct {
		name    string
		factory func() interfaces.Logger
	}{
		{"Minimal", func() interfaces.Logger { return NewMinimalLogger("test-min", false) }},
		{"Developer", func() interfaces.Logger { return NewDevelLogger("test-dev", false) }},
		{"Standard", func() interfaces.Logger { return NewStandardLogger("test-std", nil, false) }},
		{"Audit", func() interfaces.Logger { return NewAuditLogger("test-audit", nil, false) }},
		{"CloudNative", func() interfaces.Logger { return NewCloudLogger("test-cloud", nil, false) }},
		{"HighPerf", func() interfaces.Logger { return NewHighPerfLogger("test-hp", nil, false) }},
		{"Async", func() interfaces.Logger { return NewAsyncLogger("test-async", nil, false) }},
		{"NotifLogger", func() interfaces.Logger { return NewNotifLogger("test-notif-nil", nil, true) }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := tt.factory()
			if logger == nil {
				t.Fatalf("%s: initialization failed", tt.name)
			}
			defer logger.Close()

			// Check that it doesn't crash on standard logging
			logger.Info("Checking %s profile", tt.name)
			logger.Error("Checking error path for %s", tt.name)
		})
	}
}

// SlowSink for testing Audit blocking
type SlowSink struct {
	Delay time.Duration
}

func (s *SlowSink) Write(e *models.LogEntry) error {
	time.Sleep(s.Delay)
	e.Release()
	return nil
}
func (s *SlowSink) Close() error { return nil }

func TestAuditLogger_Blocking(t *testing.T) {
	// We use the LogEngine directly with a SlowSink to simulate NewAuditLogger behavior
	// since NewAuditLogger requires a network connection.
	sink := &SlowSink{Delay: 100 * time.Millisecond}
	logger := engine.LogEngine{
		Sink:         sink,
		Level:        models.LevelInfo,
		SamplingRate: 1.0,
	}

	start := time.Now()
	logger.Info("Audit message")
	elapsed := time.Since(start)

	if elapsed < 100*time.Millisecond {
		t.Errorf("Audit mode did not block! Expected > 100ms, got %v", elapsed)
	}
}

func TestAuditLogger_MissingConfig_WarnsAndDoesNotPanic(t *testing.T) {
	t.Setenv("LOG_DIR", t.TempDir())
	// Calling NewAuditLogger with nil config should warn on stderr, attach console and file fallback, and not panic
	logger := NewAuditLogger("audit-missing-test", nil, false)
	if logger == nil {
		t.Fatal("Expected non-nil logger")
	}
	defer logger.Close()

	logger.Info("Audit log message under missing remote config")
}

func TestAuditLogger_EmergencyFileFallback(t *testing.T) {
	// Point LOG_DIR at a regular file so opening the primary audit log inside it fails,
	// forcing NewAuditLogger to fall back to filepath.Join(os.TempDir(), "emergency_audit.log").
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("Failed to create blocking file: %v", err)
	}
	t.Setenv("LOG_DIR", blockingFile)

	emergencyPath := filepath.Join(os.TempDir(), "emergency_audit.log")
	_ = os.Remove(emergencyPath)
	defer func() { _ = os.Remove(emergencyPath) }()

	logger := NewAuditLogger("emergency-fallback-test", nil, false)
	if logger == nil {
		t.Fatal("Expected non-nil logger when falling back to emergency audit file")
	}

	const sentinel = "Emergency fallback log entry"
	logger.Info(sentinel)
	logger.Close()

	content, err := os.ReadFile(emergencyPath)
	if err != nil {
		t.Fatalf("Expected emergency audit file at %s, got error: %v", emergencyPath, err)
	}
	if !strings.Contains(string(content), sentinel) {
		t.Fatalf("Expected emergency audit file to contain %q, got %q", sentinel, string(content))
	}
}

// Note: Profiles like Standard, Audit, and CloudNative require a valid
// distributed_config.Config and a network connection, so they are typically
// tested using "Integration Tests" with a local mock server.

func startTestServer(t *testing.T) (string, string, func()) {
	probeLoopback(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("Loopback socket listen not permitted in sandbox: %v", err)
	}

	addr := ln.Addr().String()
	parts := strings.Split(addr, ":")
	ip := parts[0]
	port := parts[1]

	stopChan := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				select {
				case <-stopChan:
					return
				default:
					continue
				}
			}
			go func(c net.Conn) {
				defer c.Close()
				// Absorb all incoming data until connection closes
				_, _ = io.Copy(io.Discard, c)
			}(conn)
		}
	}()

	return ip, port, func() {
		close(stopChan)
		ln.Close()
	}
}

func TestNotifLogger_LocalQueue(t *testing.T) {
	t.Setenv("LOG_DIR", t.TempDir())
	ip, port, stop := startTestServer(t)
	defer stop()

	// 1. Setup Mock Config with Capability
	// Using the core struct directly to avoid complex strategy loading in tests
	configData := core.NewConfigWithCapabilities(map[string]interface{}{
		"log_server": map[string]interface{}{
			"ip":   ip,
			"port": port,
		},
	})
	configData.Common = core.CommonConfig{PublicIP: ip}
	cfg := &distributed_config.Config{Config: configData}

	// 2. Instantiate NotifLogger (Always use true for this profile)
	logger := NewNotifLogger("test-notif", cfg, true)
	if logger == nil {
		t.Fatal("Failed to create NotifLogger")
	}
	defer logger.Close()

	// 3. Setup Local Queue
	notifChan := make(chan *models.NotifMessage, 10)
	logger.SetLocalNotifQueue(notifChan)

	// 4. Trigger Notification (Error level)
	expectedMsg := "Critical failure detected"
	logger.Error(expectedMsg)

	// 5. Verify Receipt with Timeout
	select {
	case msg := <-notifChan:
		if msg.Message != expectedMsg {
			t.Errorf("Expected message %q, got %q", expectedMsg, msg.Message)
		}
	case <-time.After(2 * time.Second):
		t.Error("Timed out waiting for local notification")
	}

	// 6. Verify non-triggering Level (Info)
	logger.Info("Normal operation")
	select {
	case msg := <-notifChan:
		t.Errorf("Received unexpected notification for INFO level: %v", msg.Message)
	case <-time.After(500 * time.Millisecond):
		// Success: nothing received
	}
}

func TestProfile_AppNamePropagation(t *testing.T) {
	t.Setenv("LOG_DIR", t.TempDir())
	probeLoopback(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("Loopback socket listen not permitted in sandbox: %v", err)
	}
	defer ln.Close()

	addr := ln.Addr().String()
	parts := strings.Split(addr, ":")
	ip, port := parts[0], parts[1]

	expectedName := "test-app-123"
	detectedNameChan := make(chan string, 1)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 2048)
				n, _ := c.Read(buf)
				if strings.Contains(string(buf[:n]), expectedName) {
					select {
					case detectedNameChan <- expectedName:
					default:
					}
				}
				_, _ = io.Copy(io.Discard, c)
			}(conn)
		}
	}()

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
	configData.Common = core.CommonConfig{PublicIP: ip}
	cfg := &distributed_config.Config{Config: configData}

	// This should trigger ConnectBlocking which sends the Hello handshake
	logger := NewStandardLogger(expectedName, cfg, false)
	if logger == nil {
		t.Fatal("Failed to create StandardLogger")
	}
	defer logger.Close()

	select {
	case name := <-detectedNameChan:
		if name != expectedName {
			t.Errorf("Expected name %q to be sent, but it wasn't detected in handshake", expectedName)
		}
	case <-time.After(2 * time.Second):
		t.Error("Timed out waiting for handshake with app name")
	}
}

func TestStandardLogger_ColdBootDoesNotBlockWhenLogServerOffline(t *testing.T) {
	t.Setenv("LOG_DIR", t.TempDir())
	probeLoopback(t)

	// Allocate and immediately close a port so dial fails with ECONNREFUSED
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("Loopback socket listen not permitted: %v", err)
	}
	parts := strings.Split(ln.Addr().String(), ":")
	ip, closedPort := parts[0], parts[1]
	_ = ln.Close()

	configData := core.NewConfigWithCapabilities(map[string]interface{}{
		"log_server": map[string]interface{}{
			"ip":   ip,
			"port": closedPort,
		},
	})
	configData.Common = core.CommonConfig{PublicIP: ip}
	cfg := &distributed_config.Config{Config: configData}

	start := time.Now()
	logger := NewStandardLogger("watchdog-cold-boot-test", cfg, false)
	elapsed := time.Since(start)
	if logger == nil {
		t.Fatal("Expected non-nil StandardLogger")
	}
	defer logger.Close()

	if elapsed > 200*time.Millisecond {
		t.Fatalf("Expected non-blocking cold boot (<200ms) when log-server is offline, took %v", elapsed)
	}
	logger.Info("Cold boot log message while log-server is offline")
}

func TestBuildLogger_CustomDeclarativeProfile(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("LOG_DIR", tmpDir)

	logger := BuildLogger(ProfileSpec{
		Name:              "declarative-custom",
		ProfileLabel:      "CustomProfile",
		Level:             models.LevelDebug,
		CollectCallerInfo: true,
		SamplingRate:      1.0,
		Console:           ConsoleSpec{Enabled: true, AsyncBuffer: 64},
		File:              FileSpec{Enabled: true, SyncOnWrite: true, JSON: true},
		UseLocalNotif:     true,
	})
	if logger == nil {
		t.Fatal("Expected non-nil custom logger from BuildLogger")
	}

	wrapper, ok := logger.(*NotifLoggerWrapper)
	if !ok {
		t.Fatalf("Expected *NotifLoggerWrapper when UseLocalNotif=true, got %T", logger)
	}
	ch := make(chan *models.NotifMessage, 4)
	wrapper.SetLocalNotifQueue(ch)

	logger.Debug("declarative debug record")
	logger.Warning("declarative warning alert")

	select {
	case msg := <-ch:
		if msg.Message != "declarative warning alert" {
			t.Fatalf("Expected warning alert message, got %q", msg.Message)
		}
	case <-time.After(time.Second):
		t.Fatal("Timed out waiting for local notification from declarative profile")
	}

	wrapper.SetLocalNotifQueue(nil)
	logger.Close()
	close(ch)
}

func TestResolveTransportIdentity_UsesConcreteCommonName(t *testing.T) {
	ragCfg := &distributed_config.Config{
		Config: &core.Config{
			Common: core.CommonConfig{Name: "rag-engine"},
		},
	}
	if got := resolveTransportIdentity("rag_engine_server", ragCfg); got != "rag-engine" {
		t.Fatalf("expected concrete Common.Name 'rag-engine', got %q", got)
	}

	commonCfg := &distributed_config.Config{
		Config: &core.Config{
			Common: core.CommonConfig{Name: "common"},
		},
	}
	if got := resolveTransportIdentity("rag_engine_server", commonCfg); got != "rag_engine_server" {
		t.Fatalf("expected generic 'common' to fall back to logger name, got %q", got)
	}

	if got := resolveTransportIdentity("squad_agent", nil); got != "squad_agent" {
		t.Fatalf("expected nil config to preserve logger name, got %q", got)
	}
}

func TestBuildLogger_AppConfigLiveEndpointMigrationAndLocalSettings(t *testing.T) {
	probeLoopback(t)

	// Start two SafeSocket Cap'n Proto receivers (srv1 initial, srv2 failover)
	startCapnpReceiver := func(srvName string) (safesocket.ServerSocket, string, string, chan string) {
		srv, err := safesocket.CreateServerWithConfig("auto-hello:"+srvName, "127.0.0.1:0", safesocket.SocketConfig{
			TLSMode:         "auto",
			ShutdownTimeout: 500 * time.Millisecond,
		}, true)
		if err != nil {
			t.Fatalf("CreateServerWithConfig %s failed: %v", srvName, err)
		}
		addr, err := srv.GetAddr()
		if err != nil {
			t.Fatalf("GetAddr %s failed: %v", srvName, err)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatalf("SplitHostPort %s failed: %v", srvName, err)
		}
		msgCh := make(chan string, 64)
		go func() {
			for {
				conn, aErr := srv.Accept()
				if aErr != nil {
					return
				}
				go func(c interface {
					ReadMessage() ([]byte, error)
					Close() error
				}) {
					defer func() { _ = c.Close() }()
					for {
						raw, rErr := c.ReadMessage()
						if rErr != nil {
							return
						}
						msg, uErr := capnp.UnmarshalPacked(raw)
						if uErr != nil {
							continue
						}
						rec, rErr := capnp_logger.ReadRootLoggerMsg(msg)
						if rErr != nil {
							continue
						}
						if txt, err := rec.Message_(); err == nil {
							select {
							case msgCh <- txt:
							default:
							}
						}
					}
				}(conn)
			}
		}()
		return srv, host, port, msgCh
	}

	srv1, host1, port1, ch1 := startCapnpReceiver("log-srv-1")
	srv2, host2, port2, ch2 := startCapnpReceiver("log-srv-2")
	defer func() { _ = srv2.Close() }()

	customLogDir := filepath.Join(t.TempDir(), "custom-local-logs")
	configData := core.NewConfigWithCapabilities(map[string]interface{}{
		"log_server": map[string]interface{}{
			"ip":   host1,
			"port": port1,
		},
	})
	configData.Common = core.CommonConfig{Name: "migrate-svc", PublicIP: host1}
	configData.Local = map[string]interface{}{
		"migrate_svc": map[string]interface{}{
			"log_dir":              customLogDir,
			"log_max_bytes":        "4096",
			"log_drain_timeout_ms": "500",
		},
	}
	ac := &toolbox_config.AppConfig{
		Config:   &distributed_config.Config{Config: configData},
		Local:    configData.Local,
		Resolver: toolbox_connectivity.NewResolver(),
	}

	logger := BuildLogger(ProfileSpec{
		Name:         "migrate-svc",
		ProfileLabel: "MigrateTest",
		AppConfig:    ac,
		Level:        models.LevelInfo,
		File:         FileSpec{Enabled: true},
		Network: NetworkSpec{
			Enabled:     true,
			AsyncBuffer: 128,
			Strategy:    NetworkStrategyPerformance,
		},
	})
	defer logger.Close()

	// 1. Verify initial delivery to srv1 and custom local.<svc>.log_dir persistence
	logger.Info("before-migration-record")
	select {
	case got := <-ch1:
		if got != "before-migration-record" {
			t.Fatalf("expected 'before-migration-record' on srv1, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial log frame on srv1")
	}

	expectedFile := filepath.Join(customLogDir, "migrate-svc.log")
	if raw, err := os.ReadFile(expectedFile); err != nil || !strings.Contains(string(raw), "before-migration-record") {
		t.Fatalf("expected log file at %s containing initial record, err=%v content=%q", expectedFile, err, string(raw))
	}

	// 2. Shut down srv1 and publish srv2 endpoint via LiveConfig without restarting logger
	_ = srv1.Close()
	_, err := ac.Config.SetLocalOnly(map[string]map[string]string{
		"log_server": {
			"ip":   host2,
			"port": port2,
		},
	})
	if err != nil {
		t.Fatalf("SetLocalOnly failed: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	migrated := false
	for time.Now().Before(deadline) && !migrated {
		logger.Info("after-migration-record")
		select {
		case got := <-ch2:
			if got == "after-migration-record" {
				migrated = true
			}
		case <-time.After(80 * time.Millisecond):
		}
	}
	if !migrated {
		t.Fatal("expected liveCapWriter to migrate logger endpoint to srv2 via LiveConfig")
	}
}

func generateTestMTLSFiles(t *testing.T, dir, serverCN, clientCN string) (caFile, srvCert, srvKey, cliCert, cliKey string) {
	t.Helper()
	writePEM := func(path, blockType string, der []byte) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
		defer f.Close()
		if err := pem.Encode(f, &pem.Block{Type: blockType, Bytes: der}); err != nil {
			t.Fatalf("pem encode %s: %v", path, err)
		}
	}

	caKeyObj, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "bastien-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKeyObj.PublicKey, caKeyObj)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCertObj, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	caFile = filepath.Join(dir, "ca.crt")
	writePEM(caFile, "CERTIFICATE", caDER)

	issueLeaf := func(cn, prefix string, serial int64) (string, string) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("gen key %s: %v", cn, err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: cn},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
			DNSNames:     []string{"localhost"},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCertObj, &k.PublicKey, caKeyObj)
		if err != nil {
			t.Fatalf("create cert %s: %v", cn, err)
		}
		keyDER, err := x509.MarshalECPrivateKey(k)
		if err != nil {
			t.Fatalf("marshal key %s: %v", cn, err)
		}
		cPath := filepath.Join(dir, prefix+".crt")
		kPath := filepath.Join(dir, prefix+".key")
		writePEM(cPath, "CERTIFICATE", der)
		writePEM(kPath, "EC PRIVATE KEY", keyDER)
		return cPath, kPath
	}

	srvCert, srvKey = issueLeaf(serverCN, "server", 2)
	cliCert, cliKey = issueLeaf(clientCN, "client", 3)
	return caFile, srvCert, srvKey, cliCert, cliKey
}

func TestBuildLogger_StrictTLSModePropagatesLocalCerts(t *testing.T) {
	probeLoopback(t)
	certDir := t.TempDir()
	caFile, srvCert, srvKey, cliCert, cliKey := generateTestMTLSFiles(t, certDir, "log-server", "strict-client")

	verifyClient := true
	srv, err := safesocket.CreateServerWithConfig("auto-hello:log-server", "127.0.0.1:0", safesocket.SocketConfig{
		TLSMode:                 "strict",
		CAFile:                  caFile,
		CertFile:                srvCert,
		KeyFile:                 srvKey,
		VerifyClient:            &verifyClient,
		RequireVerifiedIdentity: true,
		ShutdownTimeout:         500 * time.Millisecond,
	}, true)
	if err != nil {
		t.Fatalf("strict mTLS server setup failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	addr, err := srv.GetAddr()
	if err != nil {
		t.Fatalf("GetAddr failed: %v", err)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("SplitHostPort failed: %v", err)
	}

	var received atomic.Int32
	gotMsgCh := make(chan string, 4)
	go func() {
		conn, aErr := srv.Accept()
		if aErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		raw, rErr := conn.ReadMessage()
		if rErr != nil {
			return
		}
		msg, uErr := capnp.UnmarshalPacked(raw)
		if uErr != nil {
			return
		}
		rec, rErr := capnp_logger.ReadRootLoggerMsg(msg)
		if rErr != nil {
			return
		}
		if txt, err := rec.Message_(); err == nil {
			received.Add(1)
			gotMsgCh <- txt
		}
	}()

	configData := core.NewConfigWithCapabilities(map[string]interface{}{
		"log_server": map[string]interface{}{
			"ip":   host,
			"port": port,
		},
	})
	configData.Common = core.CommonConfig{
		Name:     "strict-client",
		PublicIP: host,
		TLSMode:  "strict",
	}
	configData.Local = map[string]interface{}{
		"strict_client": map[string]interface{}{
			"tls": map[string]interface{}{
				"ca_file":   caFile,
				"cert_file": cliCert,
				"key_file":  cliKey,
			},
		},
	}
	ac := &toolbox_config.AppConfig{
		Config:   &distributed_config.Config{Config: configData},
		Local:    configData.Local,
		Resolver: toolbox_connectivity.NewResolver(),
	}

	logger := BuildLogger(ProfileSpec{
		Name:         "strict-client",
		ProfileLabel: "StrictMTLS",
		AppConfig:    ac,
		Level:        models.LevelInfo,
		Network: NetworkSpec{
			Enabled:     true,
			AsyncBuffer: 64,
			Strategy:    NetworkStrategyPerformance,
		},
	})
	defer logger.Close()

	logger.Info("strict-mtls-verified-frame")
	select {
	case txt := <-gotMsgCh:
		if txt != "strict-mtls-verified-frame" {
			t.Fatalf("expected 'strict-mtls-verified-frame', got %q", txt)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for mTLS Cap'n Proto frame (received=%d)", received.Load())
	}
}
