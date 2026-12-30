package profiles

// =============================================================================
// ESSENTIAL PROCESS:
// Shared profile helpers binding conn_manager directly to validated AppConfig
// for capability address resolution, local.<service>.tls + common.tls_mode mTLS
// propagation, zero-overhead LiveConfig endpoint failover on reconnect, and
// notifier / throttled drop-alert wiring across all logger profiles.
//
// DATA FLOW:
//   1. Resolves *toolbox_config.AppConfig from ProfileSpec.AppConfig or *distributed_config.Config.
//   2. Builds a non-mutating transport-scoped AppConfig view exposing service TLS settings.
//   3. Connects log_server / notif_server via conn_manager preserving auto-hello:<service>
//      and refreshes ManagedConnection endpoints from LiveConfig on error/reconnect.
//   4. Attaches LocalNotifier or AppConfig-bound RemoteNotifier and drop-alert wiring.
//
// KEY PARAMETERS:
//   - ac: Optional validated *toolbox_config.AppConfig.
//   - useLocalNotif: Selects in-process channel vs remote notif-server alerts.
// =============================================================================

import (
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/engine"
	"github.com/Bastien-Antigravity/flexible-logger/src/error_handler"
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
	"github.com/Bastien-Antigravity/flexible-logger/src/notifier"
	"github.com/Bastien-Antigravity/flexible-logger/src/sink"

	distributed_config "github.com/Bastien-Antigravity/distributed-config"
	toolbox_config "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/config"
	"github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/conn_manager"
	toolbox_connectivity "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/connectivity"
	toolbox_logger "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/logger"
)

const transientReconnectWarningWindow = 10 * time.Second

// -----------------------------------------------------------------------------

func cloneAppConfigWithLocal(src *toolbox_config.AppConfig, local map[string]interface{}) *toolbox_config.AppConfig {
	return &toolbox_config.AppConfig{
		Config:   src.Config,
		Local:    local,
		Resolver: src.Resolver,
		Profile:  src.Profile,
		Logger:   src.Logger,
		Args:     src.Args,
		Version:  src.Version,
	}
}

// resolveAppConfig normalizes either an explicit *toolbox_config.AppConfig or a
// legacy *distributed_config.Config into an AppConfig usable by conn_manager and helpers.
func resolveAppConfig(ac *toolbox_config.AppConfig, cfg *distributed_config.Config) *toolbox_config.AppConfig {
	if ac != nil {
		if ac.Local == nil && ac.Config != nil && ac.Config.Config != nil && len(ac.Config.Local) > 0 {
			return cloneAppConfigWithLocal(ac, ac.Config.Local)
		}
		return ac
	}
	if cfg == nil || cfg.Config == nil {
		return nil
	}
	return &toolbox_config.AppConfig{
		Config:   cfg,
		Local:    cfg.Local,
		Resolver: toolbox_connectivity.NewResolver(),
		Logger:   toolbox_logger.EnsureSafeLogger(nil),
	}
}

// -----------------------------------------------------------------------------

// resolveTransportIdentity returns the canonical service identity for mTLS/auto-hello
// peer authentication, preferring concrete config.Common.Name over subcommand-suffixed
// log filenames (e.g. rag_engine_server -> rag-engine) while ignoring generic "common".
func resolveTransportIdentity(name string, config *distributed_config.Config) string {
	if config != nil && config.Config != nil {
		if svc := strings.TrimSpace(config.Common.Name); svc != "" && !strings.EqualFold(svc, "common") {
			return svc
		}
	}
	return name
}

// -----------------------------------------------------------------------------

func resolveLocalServiceString(ac *toolbox_config.AppConfig, serviceKey, suffix string) string {
	if ac == nil {
		return ""
	}
	if key := strings.TrimSpace(serviceKey); key != "" {
		candidates := []string{key + "." + suffix}
		if under := strings.ReplaceAll(key, "-", "_"); under != key {
			candidates = append(candidates, under+"."+suffix)
		}
		if dash := strings.ReplaceAll(key, "_", "-"); dash != key {
			candidates = append(candidates, dash+"."+suffix)
		}
		for _, cand := range candidates {
			if val := strings.TrimSpace(ac.GetLocalString(cand)); val != "" {
				return val
			}
		}
	}
	return strings.TrimSpace(ac.GetLocalString(suffix))
}

// -----------------------------------------------------------------------------

// scopedAppConfigForTransport returns a non-mutating shallow AppConfig view whose
// local.tls map reflects local.<transportID>.tls and common.tls_mode so
// conn_manager.EstablishConnection propagates mTLS credentials and strict mode
// cleanly even when Common.Name is unset or generic "common".
func scopedAppConfigForTransport(base *toolbox_config.AppConfig, transportID string) *toolbox_config.AppConfig {
	if base == nil {
		return nil
	}

	localTLS := base.GetLocalTLSConfig(transportID)
	tlsMode := resolveLocalServiceString(base, transportID, "tls.mode")
	if tlsMode == "" && base.Config != nil && base.Config.Config != nil {
		tlsMode = strings.TrimSpace(base.Config.Common.TLSMode)
	}

	if localTLS.CertFile == "" && localTLS.KeyFile == "" && localTLS.CAFile == "" && localTLS.VerifyClient == nil && tlsMode == "" {
		return base
	}

	localCopy := make(map[string]interface{}, len(base.Local)+1)
	for k, v := range base.Local {
		localCopy[k] = v
	}

	tlsMap := make(map[string]interface{}, 5)
	if localTLS.CertFile != "" {
		tlsMap["cert_file"] = localTLS.CertFile
	}
	if localTLS.KeyFile != "" {
		tlsMap["key_file"] = localTLS.KeyFile
	}
	if localTLS.CAFile != "" {
		tlsMap["ca_file"] = localTLS.CAFile
	}
	if localTLS.VerifyClient != nil {
		tlsMap["verify_client"] = *localTLS.VerifyClient
	}
	if tlsMode != "" {
		tlsMap["mode"] = tlsMode
	}
	localCopy["tls"] = tlsMap

	return cloneAppConfigWithLocal(base, localCopy)
}

// -----------------------------------------------------------------------------

// liveCapWriter wraps a ManagedConnection with zero steady-state overhead and refreshes
// the atomic Endpoint from AppConfig LiveConfig whenever a write or reconnect fails,
// preserving the canonical "auto-hello:<service>" handshake profile.
type liveCapWriter struct {
	mc         *conn_manager.ManagedConnection
	ac         *toolbox_config.AppConfig
	capability string
}

func (w *liveCapWriter) refreshEndpoint() bool {
	if w == nil || w.mc == nil || w.ac == nil || w.capability == "" {
		return false
	}
	newAddr, err := w.ac.GetListenAddr(w.capability)
	if err != nil {
		return false
	}
	if ep := w.mc.Endpoint(); ep != nil && ep.Address == newAddr {
		return false
	}
	host, port, err := net.SplitHostPort(newAddr)
	if err != nil {
		return false
	}
	w.mc.UpdateEndpoint(host, port)
	return true
}

func (w *liveCapWriter) Write(p []byte) (int, error) {
	n, err := w.mc.Write(p)
	if err == nil {
		return n, nil
	}
	if w.refreshEndpoint() && n == 0 && !errors.Is(err, conn_manager.ErrDeliveryUnknown) {
		return w.mc.Write(p)
	}
	return n, err
}

func (w *liveCapWriter) Close() error {
	return w.mc.Close()
}

// -----------------------------------------------------------------------------

func resolveCapabilityHostPort(ac *toolbox_config.AppConfig, capability string) (string, string, bool) {
	if ac == nil || ac.Config == nil {
		return "", "", false
	}
	addr, err := ac.GetListenAddr(capability)
	if err != nil || strings.TrimSpace(addr) == "" {
		return "", "", false
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || port == "" {
		return "", "", false
	}
	return host, port, true
}

// -----------------------------------------------------------------------------

func dialLiveCapability(
	name string,
	scopedAC *toolbox_config.AppConfig,
	capability string,
	transportID string,
	nm *conn_manager.NetworkManager,
	mode conn_manager.ConnectionMode,
) io.WriteCloser {
	host, port, ok := resolveCapabilityHostPort(scopedAC, capability)
	if !ok {
		return nil
	}

	var writerRef atomic.Pointer[liveCapWriter]
	nm.OnError = func(attempt int, err error, source string, msg string) {
		if w := writerRef.Load(); w != nil {
			w.refreshEndpoint()
		}
		error_handler.ReportTransientReconnectWarning(name, source, err, transientReconnectWarningWindow)
	}

	ep := conn_manager.NewEndpoint(host, port, scopedAC.GetPublicIP(), "auto-hello:"+transportID)
	mc := nm.ConnectEndpoint(ep, mode)
	if mc == nil {
		return nil
	}
	w := &liveCapWriter{
		mc:         mc,
		ac:         scopedAC,
		capability: capability,
	}
	writerRef.Store(w)
	return w
}

// -----------------------------------------------------------------------------

func attachNotifier(
	name string,
	ac *toolbox_config.AppConfig,
	useLocalNotif bool,
	drainTimeout time.Duration,
	dropAlertInterval time.Duration,
	logger *engine.LogEngine,
	asyncSinks ...*sink.AsyncSink,
) interfaces.Logger {
	wireDropNotifier := func(n interfaces.Notifier) {
		for _, s := range asyncSinks {
			if s != nil {
				s.SetDropNotifier(n, name)
			}
		}
	}

	if useLocalNotif {
		localNotif := notifier.NewLocalNotifier()
		logger.Notifier = localNotif
		wireDropNotifier(localNotif)
		return &NotifLoggerWrapper{
			Logger:        logger,
			localNotifier: localNotif,
		}
	}

	if ac != nil {
		if _, _, ok := resolveCapabilityHostPort(ac, "notif_server"); ok {
			transportID := resolveTransportIdentity(name, ac.Config)
			scopedAC := scopedAppConfigForTransport(ac, transportID)
			nm := conn_manager.NewNetworkManager(scopedAC, nil).WithPolicy(-1, 100, 2000, 1000, 1.2, 0.1)
			remoteNotif := notifier.NewRemoteNotifierWithDialer(transportID, 0, func() io.WriteCloser {
				return dialLiveCapability("RemoteNotifier", scopedAC, "notif_server", transportID, nm, conn_manager.ModeNonBlocking)
			})
			if drainTimeout > 0 {
				remoteNotif.SetDrainTimeout(drainTimeout)
			}
			if dropAlertInterval > 0 {
				remoteNotif.SetDropAlertInterval(dropAlertInterval)
			}
			logger.Notifier = remoteNotif
			wireDropNotifier(remoteNotif)
		}
	}

	return logger
}

// -----------------------------------------------------------------------------

func attachAsyncNetworkErrorHandler(name string, asyncSink *sink.AsyncSink) {
	if asyncSink == nil {
		return
	}
	asyncSink.SetOnError(func(err error, entry *models.LogEntry) {
		if errors.Is(err, conn_manager.ErrNoConnection) {
			error_handler.ReportTransientReconnectWarning(name, "AsyncSink.worker", err, transientReconnectWarningWindow)
			return
		}
		origMsg := ""
		loggerName := name
		if entry != nil {
			origMsg = entry.Message
			if entry.LoggerName != "" {
				loggerName = entry.LoggerName
			}
		}
		error_handler.ReportInternalError(loggerName, "AsyncSink.worker", err, origMsg)
	})
}
