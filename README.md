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
![Stability](https://img.shields.io/badge/stability-production--ready-green)

A high-performance, low-allocation (sync.Pool recycled), asynchronous logging library for Go, designed for distributed systems. 

**v0.0.1 (Production Ready)**: Features hardened `sync.Pool` ownership guards (`LogEntry.Retain`/`Release` underflow protection), canonical Single Source of Truth (SSoT) Cap'n Proto schemas from `microservice-toolbox`, unified caller stack depth attribution across `Log()` and severity helpers (`logInternal`), atomic runtime controls (`SetLevel`, `SetCallerSkip`, `SetSamplingRate`), observable async buffer drop accounting (`AsyncSink.DroppedCount()`, `LocalNotifier.DroppedCount()`, `RemoteNotifier.DroppedCount()`), rate-throttled Telegram buffer-drop alerting, bounded graceful shutdown drain timeout with fast-abort and stalled-worker reporting (`ErrDrainTimeoutAborted` / `ErrWorkerShutdownStalled`), lock-synchronized `LocalNotifier` channel lifecycle, `RollingFileWriter` rename-failure preservation & opt-in `SyncOnWrite` (`fsync`), `TextSerializer` CR/LF newline escaping, declarative `ProfileSpec` / `BuildLogger` assembly, and race-verified concurrency safety.

## 📖 Documentation Directory Map

This repository separates main code entry points from rich human-onboarding and operational manuals. For deep-dives into logger behaviors, testing routines, and configurations, see the files inside `quick-overview/`:

*   [**Architecture Overview**](quick-overview/Architecture-Overview.md): Component diagrams (LogEngine, Sinks, Notifiers), internal `sync.Pool` pooling, and centralized connection mapping from the toolbox.
*   [**Features & Behavior**](quick-overview/Features-Behavior.md): Extensive detail on the 8 pre-configured **Logger Profiles** (Standard, Audit, Cloud Native, etc.), standardized connection resilience strategies (Critical, Standard, Performance), and smart dynamic metadata/caller sampling policies.
*   [**Testing Playbook**](quick-overview/Testing-Playbook.md): Strategy layers for unit, integration, and throughput benchmark execution. Guides for local mock TCP server orchestration and premium features validation.
*   [**General & Misc**](quick-overview/General-Misc.md): Safe fallback diagnostics via `os.Stderr` and tag taxonomies.

---

## Usage

All log methods use **Printf-style** format strings (`format string, args ...any`), so you can embed variables directly without `fmt.Sprintf`:

```go
package main

import (
	distributed_config "github.com/Bastien-Antigravity/distributed-config"
	flexible_logger_profiles "github.com/Bastien-Antigravity/flexible-logger/src/profiles"
)

func main() {
	// 1. Load Config
	config := distributed_config.New("standalone")

	// 2. Initialize Logger (False: Suppression of remote NOTIF connects)
	logger := flexible_logger_profiles.NewHighPerfLogger("MyApp", config, false)
    defer logger.Close()

    // 3. Log with format strings
    logger.Info("Application started")
    logger.Debug("Processing request #%d from %s", 123, "user-abc")

    // 4. Notifications (Warnings/Errors trigger this automatically if configured)
    logger.Warning("High memory usage: %d%%", 87)
}
```

### Instantiation Examples

Each profile is optimized for a specific scenario:

```go
import "github.com/Bastien-Antigravity/flexible-logger/src/profiles"

// 1. Standard (Balanced)
logger := profiles.NewStandardLogger("my-service", config, false)

// 2. Cloud Native (JSON for Kubernetes)
logger := profiles.NewCloudLogger("my-service", config, false)

// 3. Audit (Synchronous Local fsync + Blocking TCP Stream)
logger := profiles.NewAuditLogger("my-service", config, false)

// 4. High Perf (Async SafeSocket TCP Network Only)
logger := profiles.NewHighPerfLogger("my-service", config, false)

// 5. Async (Fully Non-Blocking: Async Console + Async Text File + Async Cap'n Proto Network)
logger := profiles.NewAsyncLogger("my-service", config, false)

// 6. Notif Logger (Local Event Reaction)
notifLogger := profiles.NewNotifLogger("my-service", config, true)
notifLogger.SetLocalNotifQueue(myNotifChannel) // React to errors in-process

// 7. Minimal (Simple Async Console)
logger := profiles.NewMinimalLogger("cli-app", false)

// 8. Development (Verbose & Synchronous)
logger := profiles.NewDevelLogger("dev-app", false)

// Custom Declarative Pipeline (compose destinations, serializers, buffering, and fsync)
custom := profiles.BuildLogger(profiles.ProfileSpec{
	Name:    "custom-svc",
	Console: profiles.ConsoleSpec{Enabled: true, AsyncBuffer: 512},
	File:    profiles.FileSpec{Enabled: true, SyncOnWrite: true, JSON: true},
})
```
