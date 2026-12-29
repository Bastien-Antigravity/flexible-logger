---
microservice: flexible-logger
type: repository
status: active
language: go
version: 0.0.1
tags:
- '#service/flexible-logger'
- '#domain/observability'
- '#zone/3-fleet'
- '#type/repository'
- '#state/active'
---

# Flexible Logger

![Version](https://img.shields.io/badge/version-0.0.1-blue)
![Stability](https://img.shields.io/badge/stability-release--candidate-green)

A pure-Go, low-allocation (`sync.Pool` recycled), lock-free asynchronous logging engine for distributed microservices in the Bastien-Antigravity ecosystem.

**v0.0.1 (Release Candidate)**: Features lock-free atomic `AsyncSink` and `RemoteNotifier` write/shutdown gates (zero hot-path mutexes), single-allocation `TextSerializer` (`536 ns/op`, `1 alloc/op`, byte-exact `log-server` & `watchdog-agent` column parity), arena-recycled SSoT Cap'n Proto `CapnpSerializer` (`msg.Release()` + empty-field pointer elision), 0-arg literal-`%` safe and `"%s"` zero-alloc formatting fast path, lock-free `math/rand/v2` sampling, `AppConfig`-bound `conn_manager` mTLS (`local.<svc>.tls` + `common.tls_mode`) and zero-overhead `LiveConfig` endpoint failover (`liveCapWriter`), config-first `ResolveLogPath` (delegating to `microservice-toolbox/go/pkg/utils.GetBaseDir()`), canonical 8-column `error_handler` diagnostics (`WARNING`/`ERROR`/`CRITICAL`), hardened `sync.Pool` ownership guards (`LogEntry.Retain`/`Release` underflow protection), bounded graceful shutdown drain timeout (`ErrDrainTimeoutAborted` / `ErrWorkerShutdownStalled`), `RollingFileWriter` rename-failure preservation & opt-in `SyncOnWrite` (`fsync`), declarative `ProfileSpec` / `BuildLogger` assembly, and race-verified concurrency safety.

## 📖 Documentation Map

*   [**Architecture**](ARCHITECTURE.md): Layered pipeline diagram, lock-free concurrency design, SoC boundaries vs `universal-logger` & `microservice-toolbox`, and measured `-benchmem` benchmarks.
*   [**Testing Guide**](TESTING.md): Zone-1 standalone Go race tests, `-benchmem` benchmarks, and Zone-2 cross-repository drop-in scenarios (`sandbox-testing`).
*   [**Quick Overview: Architecture**](quick-overview/Architecture-Overview.md): Component deep-dive for human onboarding.
*   [**Quick Overview: Features & Behavior**](quick-overview/Features-Behavior.md): Detailed reference for the 8 logger profiles, connection strategies, metadata/caller policies, and throttled drop alerting.
*   [**Quick Overview: Testing Playbook**](quick-overview/Testing-Playbook.md): Verification matrix and CI/release quality gates.
*   [**Quick Overview: General & Misc**](quick-overview/General-Misc.md): Fallback diagnostics, FAQ, and tag taxonomy.

---

## Usage

All log methods use **Printf-style** format strings (`format string, args ...any`). When called with 0 arguments, strings are emitted verbatim without `fmt.Sprintf` overhead (preserving literal `%` safely).

```go
package main

import (
	toolbox_config "github.com/Bastien-Antigravity/microservice-toolbox/go/pkg/config"
	"github.com/Bastien-Antigravity/flexible-logger/src/models"
	"github.com/Bastien-Antigravity/flexible-logger/src/profiles"
)

func main() {
	// 1. Load validated AppConfig (carries capabilities, local.<svc>.tls, and local.<svc>.log_dir)
	appConfig, err := toolbox_config.LoadConfig("standalone", nil)
	if err != nil {
		panic(err)
	}
	defer appConfig.Close()

	// 2. Build declarative logger bound directly to AppConfig (mTLS + LiveConfig endpoint failover)
	logger := profiles.BuildLogger(profiles.ProfileSpec{
		Name:              "my-service",
		AppConfig:         appConfig,
		Level:             models.LevelInfo,
		CollectCallerInfo: true,
		Console:           profiles.ConsoleSpec{Enabled: true},
		File:              profiles.FileSpec{Enabled: true},
		Network: profiles.NetworkSpec{
			Enabled:     true,
			AsyncBuffer: 4096,
			Strategy:    profiles.NetworkStrategyPerformance,
		},
		EnableRemoteNotif: true,
	})
	defer logger.Close()

	// 3. Emit canonical logs across the 11 active levels
	logger.Info("Application started")
	logger.Debug("Processing request #%d from %s", 123, "user-abc")
	logger.Warning("High memory usage: %d%%", 87)
}
```

### Preset Profile Constructors

Each preset profile also accepts `*distributed_config.Config` directly (wrapped on the cold path into a transport-scoped `AppConfig`):

```go
import "github.com/Bastien-Antigravity/flexible-logger/src/profiles"

// 1. Standard (Sync Console + Sync File + Async Cap'n Proto Network)
logger := profiles.NewStandardLogger("my-service", config, false)

// 2. Cloud Native (Async JSON Console + Async JSON File + Async Cap'n Proto Network)
logger := profiles.NewCloudLogger("my-service", config, false)

// 3. Audit (Synchronous Console + Local fsync File + Blocking TCP Stream)
logger := profiles.NewAuditLogger("my-service", config, false)

// 4. High Perf (Async SafeSocket TCP Network Only, 16,384 buffer)
logger := profiles.NewHighPerfLogger("my-service", config, false)

// 5. Async (Fully Non-Blocking: Async Console + Async Text File + Async Cap'n Proto Network)
logger := profiles.NewAsyncLogger("my-service", config, false)

// 6. Notif Logger (Async Pipeline + In-Process Local Event Queue)
notifLogger := profiles.NewNotifLogger("my-service", config, true)
notifLogger.SetLocalNotifQueue(myNotifChannel)

// 7. Minimal (Simple Async Console, 1,024 buffer)
logger := profiles.NewMinimalLogger("cli-app", false)

// 8. Development (Verbose Debug, Synchronous Console + File)
logger := profiles.NewDevelLogger("dev-app", false)
```
