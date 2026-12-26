package profiles

// =============================================================================
// ESSENTIAL PROCESS: Declarative logger pipeline builder composing console, rolling file, and SafeSocket network sinks from a single ProfileSpec configuration.
//
// DATA FLOW:
//   1. Evaluates ConsoleSpec, FileSpec, and NetworkSpec to construct concrete sinks.
//   2. Wraps async-configured destinations in AsyncSink buffers and tracks them for drop alerting.
//   3. Composes active sinks into LogEngine and wires LocalNotifier or RemoteNotifier.
//
// KEY PARAMETERS:
//   - ProfileSpec: Declarative specification of destinations, serializers, buffering, and durability.
//   - BuildLogger: Factory assembling an interfaces.Logger from ProfileSpec.
// =============================================================================

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Bastien-Antigravity/flexible-logger/src/engine"
	"github.com/Bastien-Antigravity/flexible-logger/src/factory"
	"github.com/Bastien-Antigravity/flexible-logger/src/helpers"
	"github.com/Bastien-Antigravity/flexible-logger/src/interfaces"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
	"github.com/Bastien-Antigravity/flexible-logger/src/serializers"
	"github.com/Bastien-Antigravity/flexible-logger/src/sink"

	distributed_config "github.com/Bastien-Antigravity/distributed-config"
	"github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/conn_manager"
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
	Config              *distributed_config.Config
	Level               models.Level
	CollectCallerInfo   bool
	SamplingRate        float64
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

func wrapOptionalAsync(target interfaces.Sink, bufferSize int) (interfaces.Sink, *sink.AsyncSink) {
	if bufferSize <= 0 {
		return target, nil
	}
	as := sink.NewAsyncSink(target, bufferSize)
	return as, as
}

// -----------------------------------------------------------------------------

func buildConsoleSink(spec ConsoleSpec) (interfaces.Sink, *sink.AsyncSink) {
	var base interfaces.Sink
	if spec.JSON {
		base = sink.NewWriterSink(os.Stderr, serializers.NewJSONSerializer())
	} else {
		base = sink.NewConsoleSink()
	}
	return wrapOptionalAsync(base, spec.AsyncBuffer)
}

// -----------------------------------------------------------------------------

func openAuditEmergencyFile(label, primaryPath string, primaryErr error, syncOnWrite bool) *sink.RollingFileWriter {
	emergencyPath := filepath.Join(os.TempDir(), "emergency_audit.log")
	fmt.Fprintf(os.Stderr, "[LOGGER-AUDIT-ERROR] %s: Failed to open primary audit log %s: %v, attempting emergency audit fallback at %s\n", label, primaryPath, primaryErr, emergencyPath)
	ef, eErr := sink.NewRollingFileWriter(emergencyPath, 10*1024*1024, 2)
	if eErr != nil {
		fmt.Fprintf(os.Stderr, "[LOGGER-AUDIT-ERROR] %s: CRITICAL: Emergency audit log %s also failed: %v, falling back to console sink\n", label, emergencyPath, eErr)
		return nil
	}
	if syncOnWrite {
		ef.SetSyncOnWrite(true)
	}
	return ef
}

// -----------------------------------------------------------------------------

func buildFileSink(name, label string, spec FileSpec) (interfaces.Sink, *sink.AsyncSink) {
	logPath := helpers.GetLogPath(name)
	rfw, err := sink.NewRollingFileWriter(logPath, 10*1024*1024, 5)
	if err != nil {
		if spec.EmergencyFallback {
			rfw = openAuditEmergencyFile(label, logPath, err, spec.SyncOnWrite)
		} else if spec.WarnOnOpenError {
			fmt.Fprintf(os.Stderr, "%s: Failed to open log file %s: %v, continuing without file sink\n", label, logPath, err)
		}
		if rfw == nil {
			return nil, nil
		}
	} else if spec.SyncOnWrite {
		rfw.SetSyncOnWrite(true)
	}

	ws := sink.NewWriterSink(rfw, selectTextOrJSONSerializer(spec.JSON))
	return wrapOptionalAsync(ws, spec.AsyncBuffer)
}

// -----------------------------------------------------------------------------

func newStrategyManager(name string, strategy NetworkStrategy) *conn_manager.NetworkManager {
	var nm *conn_manager.NetworkManager
	switch strategy {
	case NetworkStrategyCritical:
		nm = conn_manager.NewCriticalStrategy(nil)
	case NetworkStrategyCloud:
		nm = conn_manager.NewNetworkManagerWithPolicy(-1, 200, 5000, 2000, 2.0, 0.2)
	default:
		nm = conn_manager.NewPerformanceStrategy(nil)
	}
	attachNetworkReconnectErrorHandler(name, nm)
	return nm
}

// -----------------------------------------------------------------------------

func buildNetworkSink(name, label string, cfg *distributed_config.Config, spec NetworkSpec) (interfaces.Sink, *sink.AsyncSink) {
	lsCap, ok := resolveServerCap(cfg, "log_server")
	if !ok {
		if spec.WarnOnMissingCap {
			fmt.Fprintf(os.Stderr, "%s: Missing or invalid 'log_server' capability in config for service %q - running local-only\n", label, name)
		}
		return nil, nil
	}

	nm := newStrategyManager(name, spec.Strategy)
	mode := conn_manager.ModeNonBlocking
	if spec.BlockingConnect {
		mode = conn_manager.ModeIndefinite
	}

	transportID := resolveTransportIdentity(name, cfg)
	conn := nm.Connect(&lsCap.IP, &lsCap.Port, publicIPPtr(cfg), "auto-hello:"+transportID, mode)
	if conn == nil {
		fmt.Fprintf(os.Stderr, "%s: Failed to initialize log_server connection for service %q\n", label, name)
		return nil, nil
	}

	ws := sink.NewWriterSink(conn, serializers.NewCapnpSerializer())
	if spec.AsyncBuffer <= 0 {
		return ws, nil
	}
	asyncNet := sink.NewAsyncSink(ws, spec.AsyncBuffer)
	attachAsyncNetworkErrorHandler(name, asyncNet)
	return asyncNet, asyncNet
}

// -----------------------------------------------------------------------------

func assembleSinks(spec ProfileSpec, label string) ([]interfaces.Sink, []*sink.AsyncSink) {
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
		appendSink(buildConsoleSink(spec.Console))
	}
	if spec.File.Enabled {
		appendSink(buildFileSink(spec.Name, label, spec.File))
	}
	if spec.Network.Enabled {
		appendSink(buildNetworkSink(spec.Name, label, spec.Config, spec.Network))
	}
	if len(sinks) == 0 && (spec.Console.FallbackOnly || spec.Console.Enabled) {
		fmt.Fprintf(os.Stderr, "%s: primary destinations unavailable, falling back to console sink\n", label)
		appendSink(buildConsoleSink(ConsoleSpec{Enabled: true, AsyncBuffer: spec.Console.AsyncBuffer, JSON: spec.Console.JSON}))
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

	sinks, asyncSinks := assembleSinks(spec, label)

	var rootSink interfaces.Sink
	if len(sinks) == 1 {
		rootSink = sinks[0]
	} else {
		rootSink = sink.NewMultiSink(sinks...)
	}

	logger := factory.CreateLogEngine(spec.Name, level, rootSink, spec.CollectCallerInfo, sampling).(*engine.LogEngine)

	if !spec.UseLocalNotif && spec.WarnMissingNotifCap {
		if _, ok := resolveServerCap(spec.Config, "notif_server"); !ok {
			fmt.Fprintf(os.Stderr, "%s: WARNING: Missing or invalid 'notif_server' capability in config for service %q - remote security alerts DISABLED\n", label, spec.Name)
		}
	}

	var notifCfg *distributed_config.Config
	if spec.EnableRemoteNotif {
		notifCfg = spec.Config
	}
	return attachNotifier(spec.Name, notifCfg, spec.UseLocalNotif, logger, asyncSinks...)
}
