package profiles

// =============================================================================
// ESSENTIAL PROCESS: Shared profile helpers resolving server capabilities, public IP pointers, and notifier/drop-alert wiring across all logger profiles.
//
// DATA FLOW:
//   1. Safely inspects optional *distributed_config.Config for server endpoints.
//   2. Attaches LocalNotifier or RemoteNotifier to LogEngine.
//   3. Wires throttled buffer-drop alerting across all asynchronous sinks.
//
// KEY PARAMETERS:
//   - config: Optional distributed-config pointer (nil-safe).
//   - useLocalNotif: Selects in-process channel vs remote notif-server alerts.
// =============================================================================

import (
	"errors"
	"strings"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/engine"
	"github.com/Bastien-Antigravity/flexible-logger/src/error_handler"
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
	"github.com/Bastien-Antigravity/flexible-logger/src/notifier"
	"github.com/Bastien-Antigravity/flexible-logger/src/sink"

	distributed_config "github.com/Bastien-Antigravity/distributed-config"
	"github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/conn_manager"
)

const transientReconnectWarningWindow = 10 * time.Second

// -----------------------------------------------------------------------------

type serverCap struct {
	IP   string `json:"ip"`
	Port string `json:"port"`
}

// -----------------------------------------------------------------------------

func resolveServerCap(config *distributed_config.Config, key string) (serverCap, bool) {
	if config == nil || config.Config == nil {
		return serverCap{}, false
	}
	var capCfg serverCap
	if err := config.GetCapability(key, &capCfg); err == nil && capCfg.IP != "" {
		return capCfg, true
	}
	return serverCap{}, false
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

func publicIPPtr(config *distributed_config.Config) *string {
	if config != nil && config.Config != nil {
		return &config.Common.PublicIP
	}
	empty := ""
	return &empty
}

// -----------------------------------------------------------------------------

func attachNotifier(name string, config *distributed_config.Config, useLocalNotif bool, logger *engine.LogEngine, asyncSinks ...*sink.AsyncSink) interfaces.Logger {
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

	if nsCap, ok := resolveServerCap(config, "notif_server"); ok {
		transportID := resolveTransportIdentity(name, config)
		remoteNotif := notifier.NewRemoteNotifier(&nsCap.IP, &nsCap.Port, publicIPPtr(config), transportID)
		logger.Notifier = remoteNotif
		wireDropNotifier(remoteNotif)
	}

	return logger
}

// -----------------------------------------------------------------------------

func attachNetworkReconnectErrorHandler(name string, nm *conn_manager.NetworkManager) {
	nm.OnError = func(attempt int, err error, source string, msg string) {
		error_handler.ReportTransientReconnectWarning(name, source, err, transientReconnectWarningWindow)
	}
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
