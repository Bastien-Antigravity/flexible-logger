package profiles

// =============================================================================
// ESSENTIAL PROCESS:
// Declarative logger pipeline builder composing console, rolling file, and
// AppConfig-bound SafeSocket network sinks from a single ProfileSpec configuration.
// All internal builder diagnostics route through canonical 8-column error_handler
// levels (WARNING, ERROR, CRITICAL).
//
// DATA FLOW:
//   1. Normalizes AppConfig and resolves config-first file/rotation/drain knobs.
//   2. Evaluates ConsoleSpec, FileSpec, and NetworkSpec to construct concrete sinks.
//   3. Wraps async-configured destinations in lock-free AsyncSink buffers and
//      tracks them for throttled drop alerting and bounded shutdown drain.
//   4. Composes active sinks into LogEngine and wires LocalNotifier or RemoteNotifier.
//
// KEY PARAMETERS:
//   - ProfileSpec: Declarative specification of destinations, serializers, buffering, and durability.
//   - BuildLogger: Factory assembling an interfaces.Logger from ProfileSpec.
// =============================================================================

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Bastien-Antigravity/flexible-logger/src/engine"
	"github.com/Bastien-Antigravity/flexible-logger/src/error_handler"
	"github.com/Bastien-Antigravity/flexible-logger/src/factory"
	"github.com/Bastien-Antigravity/flexible-logger/src/helpers"
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
	"github.com/Bastien-Antigravity/flexible-logger/src/serializers"
	"github.com/Bastien-Antigravity/flexible-logger/src/sink"

	distributed_config "github.com/Bastien-Antigravity/distributed-config"
	toolbox_config "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/config"
	"github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/conn_manager"
)

const (
	defaultFileMaxBytes   int64 = 10 * 1024 * 1024
	defaultFileMaxBackups       = 5
)

// -----------------------------------------------------------------------------

// NetworkStrategy selects the microservice-toolbox connection resilience policy.
type NetworkStrategy int

const (
	// NetworkStrategyPerformance uses aggressive non-blocking timeouts for low-latency streaming.
	NetworkStrategyPerformance NetworkStrategy = iota
	// NetworkStrategyCloud uses exponential backoff tuned for containerized pod startup ordering.
	NetworkStrategyCloud
	// NetworkStrategyCritical uses indefinite retry backoff for synchronous blocking audit streams.
	NetworkStrategyCritical
)

// -----------------------------------------------------------------------------

// ConsoleSpec configures stderr console output for a logger profile.
type ConsoleSpec struct {
	Enabled      bool
	AsyncBuffer  int
	JSON         bool
	FallbackOnly bool
}

// -----------------------------------------------------------------------------

// FileSpec configures local rolling file persistence for a logger profile.
type FileSpec struct {
	Enabled           bool
	FilePath          string
	LogDir            string
	MaxBytes          int64
	MaxBackups        int
	AsyncBuffer       int
	JSON              bool
	SyncOnWrite       bool
	EmergencyFallback bool
	WarnOnOpenError   bool
}

// -----------------------------------------------------------------------------

// NetworkSpec configures Cap'n Proto SafeSocket network streaming to log-server.
type NetworkSpec struct {
	Enabled          bool
	AsyncBuffer      int
	Strategy         NetworkStrategy
	BlockingConnect  bool
	WarnOnMissingCap bool
}

// -----------------------------------------------------------------------------

// ProfileSpec declaratively defines a complete logger pipeline topology.
type ProfileSpec struct {
	Name                string
	ProfileLabel        string
	AppConfig           *toolbox_config.AppConfig
	Config              *distributed_config.Config
	Level               models.Level
	CollectCallerInfo   bool
	SamplingRate        float64
	AsyncDrainTimeout   time.Duration
	DropAlertInterval   time.Duration
	Console             ConsoleSpec
	File                FileSpec
	Network             NetworkSpec
	UseLocalNotif       bool
	EnableRemoteNotif   bool
	WarnMissingNotifCap bool
}

// -----------------------------------------------------------------------------

func selectTextOrJSONSerializer(useJSON bool) interfaces.Serializer {
	if useJSON {
		return serializers.NewJSONSerializer()
	}
	return serializers.NewTextSerializer()
}

// -----------------------------------------------------------------------------

func resolveLocalInt64(ac *toolbox_config.AppConfig, serviceKey, suffix string, explicit, fallback int64) int64 {
	if explicit > 0 {
		return explicit
	}
	if raw := resolveLocalServiceString(ac, serviceKey, suffix); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			return v
		}
	}
	return fallback
}

func resolveLocalDuration(ac *toolbox_config.AppConfig, serviceKey, suffix string, unit time.Duration, explicit time.Duration) time.Duration {
	if explicit > 0 {
		return explicit
	}
	if raw := resolveLocalServiceString(ac, serviceKey, suffix); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			return time.Duration(v) * unit
		}
	}
	return 0
}

// -----------------------------------------------------------------------------

func wrapOptionalAsync(target interfaces.Sink, bufferSize int, drainTimeout, dropAlertInterval time.Duration) (interfaces.Sink, *sink.AsyncSink) {
	if bufferSize <= 0 {
		return target, nil
	}
	as := sink.NewAsyncSink(target, bufferSize)
	if drainTimeout > 0 {
		as.SetDrainTimeout(drainTimeout)
	}
	if dropAlertInterval > 0 {
		as.SetDropAlertInterval(dropAlertInterval)
	}
	return as, as
}

// -----------------------------------------------------------------------------

func buildConsoleSink(spec ConsoleSpec, drainTimeout, dropAlertInterval time.Duration) (interfaces.Sink, *sink.AsyncSink) {
	var base interfaces.Sink
	if spec.JSON {
		base = sink.NewWriterSink(os.Stderr, serializers.NewJSONSerializer())
	} else {
		base = sink.NewConsoleSink()
	}
	return wrapOptionalAsync(base, spec.AsyncBuffer, drainTimeout, dropAlertInterval)
}

// -----------------------------------------------------------------------------

func openAuditEmergencyFile(label, primaryPath string, primaryErr error, maxBytes int64, syncOnWrite bool) *sink.RollingFileWriter {
	emergencyPath := filepath.Join(os.TempDir(), "emergency_audit.log")
	error_handler.ReportInternalError(
		label,
		"AuditFile.Open",
		fmt.Errorf("failed to open primary audit log %s (%w); attempting emergency fallback %s", primaryPath, primaryErr, emergencyPath),
		primaryPath,
	)
	ef, eErr := sink.NewRollingFileWriter(emergencyPath, maxBytes, 2)
	if eErr != nil {
		error_handler.ReportInternalCritical(
			label,
			"AuditFile.EmergencyFallback",
			fmt.Errorf("emergency audit log %s also failed (%w); falling back to console sink", emergencyPath, eErr),
			emergencyPath,
		)
		return nil
	}
	if syncOnWrite {
		ef.SetSyncOnWrite(true)
	}
	return ef
}

// -----------------------------------------------------------------------------

func buildFileSink(name, label string, ac *toolbox_config.AppConfig, spec FileSpec, drainTimeout, dropAlertInterval time.Duration) (interfaces.Sink, *sink.AsyncSink) {
	maxBytes := resolveLocalInt64(ac, name, "log_max_bytes", spec.MaxBytes, defaultFileMaxBytes)
	maxBackups := int(resolveLocalInt64(ac, name, "log_max_backups", int64(spec.MaxBackups), defaultFileMaxBackups))

	logPath, err := helpers.ResolveLogPath(name, spec.FilePath, spec.LogDir, ac)
	var rfw *sink.RollingFileWriter
	if err == nil {
		rfw, err = sink.NewRollingFileWriter(logPath, maxBytes, maxBackups)
	}
	if err != nil {
		if spec.EmergencyFallback {
			rfw = openAuditEmergencyFile(label, logPath, err, maxBytes, spec.SyncOnWrite)
		} else if spec.WarnOnOpenError {
			error_handler.ReportInternalWarning(
				label,
				"FileSink.Open",
				fmt.Sprintf("failed to open log file %s (%v); continuing without file sink", logPath, err),
			)
		}
		if rfw == nil {
			return nil, nil
		}
	} else if spec.SyncOnWrite {
		rfw.SetSyncOnWrite(true)
	}

	ws := sink.NewWriterSink(rfw, selectTextOrJSONSerializer(spec.JSON))
	return wrapOptionalAsync(ws, spec.AsyncBuffer, drainTimeout, dropAlertInterval)
}

// -----------------------------------------------------------------------------

func newStrategyManager(ac *toolbox_config.AppConfig, strategy NetworkStrategy) *conn_manager.NetworkManager {
	nm := conn_manager.NewNetworkManager(ac, nil)
	switch strategy {
	case NetworkStrategyCritical:
		return nm.WithPolicy(-1, 200, 10000, 5000, 2.0, 0.2)
	case NetworkStrategyCloud:
		return nm.WithPolicy(-1, 200, 5000, 2000, 2.0, 0.2)
	default:
		return nm.WithPolicy(-1, 100, 2000, 1000, 1.2, 0.1)
	}
}

// -----------------------------------------------------------------------------

func buildNetworkSink(name, label string, ac *toolbox_config.AppConfig, spec NetworkSpec, drainTimeout, dropAlertInterval time.Duration) (interfaces.Sink, *sink.AsyncSink) {
	if _, _, ok := resolveCapabilityHostPort(ac, "log_server"); !ok {
		if spec.WarnOnMissingCap {
			error_handler.ReportInternalWarning(
				label,
				"NetworkSink.Capability",
				fmt.Sprintf("missing or invalid 'log_server' capability in config for service %q; running local-only", name),
			)
		}
		return nil, nil
	}

	transportID := resolveTransportIdentity(name, ac.Config)
	scopedAC := scopedAppConfigForTransport(ac, transportID)
	nm := newStrategyManager(scopedAC, spec.Strategy)

	mode := conn_manager.ModeNonBlocking
	if spec.BlockingConnect {
		mode = conn_manager.ModeIndefinite
	}

	conn := dialLiveCapability(name, scopedAC, "log_server", transportID, nm, mode)
	if conn == nil {
		error_handler.ReportInternalError(label, "NetworkSink.Connect", fmt.Errorf("failed to initialize log_server connection for service %q", name), "")
		return nil, nil
	}

	ws := sink.NewWriterSink(conn, serializers.NewCapnpSerializer())
	if spec.AsyncBuffer <= 0 {
		return ws, nil
	}
	asyncNet := sink.NewAsyncSink(ws, spec.AsyncBuffer)
	if drainTimeout > 0 {
		asyncNet.SetDrainTimeout(drainTimeout)
	}
	if dropAlertInterval > 0 {
		asyncNet.SetDropAlertInterval(dropAlertInterval)
	}
	attachAsyncNetworkErrorHandler(name, asyncNet)
	return asyncNet, asyncNet
}

// -----------------------------------------------------------------------------

func assembleSinks(spec ProfileSpec, ac *toolbox_config.AppConfig, label string, drainTimeout, dropAlertInterval time.Duration) ([]interfaces.Sink, []*sink.AsyncSink) {
	var sinks []interfaces.Sink
	var asyncSinks []*sink.AsyncSink

	appendSink := func(s interfaces.Sink, as *sink.AsyncSink) {
		if s != nil {
			sinks = append(sinks, s)
		}
		if as != nil {
			asyncSinks = append(asyncSinks, as)
		}
	}

	if spec.Console.Enabled && !spec.Console.FallbackOnly {
		appendSink(buildConsoleSink(spec.Console, drainTimeout, dropAlertInterval))
	}
	if spec.File.Enabled {
		appendSink(buildFileSink(spec.Name, label, ac, spec.File, drainTimeout, dropAlertInterval))
	}
	if spec.Network.Enabled {
		appendSink(buildNetworkSink(spec.Name, label, ac, spec.Network, drainTimeout, dropAlertInterval))
	}
	if len(sinks) == 0 && (spec.Console.FallbackOnly || spec.Console.Enabled) {
		error_handler.ReportInternalWarning(label, "BuildLogger.Fallback", "primary destinations unavailable; falling back to console sink")
		appendSink(buildConsoleSink(ConsoleSpec{Enabled: true, AsyncBuffer: spec.Console.AsyncBuffer, JSON: spec.Console.JSON}, drainTimeout, dropAlertInterval))
	}
	return sinks, asyncSinks
}

// -----------------------------------------------------------------------------

// BuildLogger constructs a complete interfaces.Logger pipeline from a declarative ProfileSpec.
func BuildLogger(spec ProfileSpec) interfaces.Logger {
	label := spec.ProfileLabel
	if label == "" {
		label = "FlexibleLogger"
	}
	level := spec.Level
	if level == models.LevelNotSet {
		level = models.LevelInfo
	}
	sampling := spec.SamplingRate
	if sampling <= 0 {
		sampling = 1.0
	}

	ac := resolveAppConfig(spec.AppConfig, spec.Config)
	drainTimeout := resolveLocalDuration(ac, spec.Name, "log_drain_timeout_ms", time.Millisecond, spec.AsyncDrainTimeout)
	dropAlertInterval := resolveLocalDuration(ac, spec.Name, "log_drop_alert_sec", time.Second, spec.DropAlertInterval)

	sinks, asyncSinks := assembleSinks(spec, ac, label, drainTimeout, dropAlertInterval)

	var rootSink interfaces.Sink
	if len(sinks) == 1 {
		rootSink = sinks[0]
	} else {
		rootSink = sink.NewMultiSink(sinks...)
	}

	logger := factory.CreateLogEngine(spec.Name, level, rootSink, spec.CollectCallerInfo, sampling).(*engine.LogEngine)

	if !spec.UseLocalNotif && spec.WarnMissingNotifCap {
		if _, _, ok := resolveCapabilityHostPort(ac, "notif_server"); !ok {
			error_handler.ReportInternalWarning(
				label,
				"Notifier.Capability",
				fmt.Sprintf("missing or invalid 'notif_server' capability in config for service %q; remote security alerts disabled", spec.Name),
			)
		}
	}

	var notifAC *toolbox_config.AppConfig
	if spec.EnableRemoteNotif {
		notifAC = ac
	}
	return attachNotifier(spec.Name, notifAC, spec.UseLocalNotif, drainTimeout, dropAlertInterval, logger, asyncSinks...)
}
