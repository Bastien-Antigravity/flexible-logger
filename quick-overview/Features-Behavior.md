---
microservice: flexible-logger
type: behavior
status: active
tags:
- '#ai/ignore'
- '#service/flexible-logger'
- '#domain/observability'
- '#zone/3-fleet'
- '#type/behavior'
- '#state/active'
---
# Features & Behavior

This document details the operational behavior, profiles, metadata policies, and connection resilience strategies of the Flexible Logger.

---

## Core Features

*   **Low Allocation & Optimized Serializers**: Employs `sync.Pool` for `LogEntry` structs, 0-arg/`"%s"` zero-alloc message formatting, single-buffer `TextSerializer` (`536 ns/op`, `352 B/op`, `1 alloc/op` — down from `24 allocs/op`), and arena-recycled `CapnpSerializer` (`msg.Release()` + empty-field pointer elision; measure via `make bench`).
*   **Lock-Free Asynchronous Caller I/O**: Decouples application execution from downstream file/socket I/O via lock-free atomic `writeState`/`sendState` gates in `AsyncSink` and `RemoteNotifier` (zero hot-path mutex contention).
*   **Structured & Binary Formats**: Native SSoT Cap'n Proto serialization (all 12 canonical levels), Unix-LF structured JSONL for container collectors, and byte-exact 8-column text matching Rust `log-server` and `watchdog-agent/src/shipper/parser.go`.
*   **AppConfig mTLS & Live Endpoint Failover**: Integrates `conn_manager.NewNetworkManager` bound to a transport-scoped `AppConfig` (`local.<svc>.tls` + `common.tls_mode`) and `liveCapWriter` so network sinks automatically authenticate via `auto-hello:<service>` mTLS on remote/strict targets and migrate to updated `LiveConfig` endpoints on reconnect without restarts.
*   **Decoupled Alerts & Notifications**: High-severity events (`WARNING`, `ERROR`, `CRITICAL`) bypass standard sink queues via lock-free `RemoteNotifier` or lock-synchronized programmatic `LocalNotifier` channels.
*   **Throttled Buffer-Drop Alerting**: When async buffers saturate (`DropNewest` policy), drops release ownership (`entry.Release()`), increment atomic `DroppedCount()`, emit a canonical `WARNING` diagnostic via `error_handler.ReportInternalWarning` (never `ERROR`), and dispatch throttled `#telegram` alerts (default 60s window).
*   **Bounded Graceful Shutdown**: `AsyncSink.Close()` and `RemoteNotifier.Close()` drain active senders atomically and enforce a configurable drain timeout (default 2s), distinguishing clean drain (`nil`), confirmed worker abort (`ErrDrainTimeoutAborted` / `ErrNotifierDrainTimeout`), and uninterruptible stalled downstream sinks (`ErrWorkerShutdownStalled` / `ErrNotifierWorkerStalled`).
*   **Single Source of Truth (SSoT) Wire Schemas**: Consumes `logger.capnp` and `notifier.capnp` directly from `microservice-toolbox/go/pkg/schemas/{logger,notifier}` with zero local duplication.
*   **Local Crash-Durable Audit Logging**: `NewAuditLogger` enforces 100% sampling (`1.0`), synchronous `fsync` (`SyncOnWrite`) local file persistence with an emergency fallback file (`os.TempDir()/emergency_audit.log`), observable `WriterSink.WriteErrors()`, and blocking `ModeIndefinite` TCP stream writes.
*   **Declarative Profile Assembly & Config-First Dynamism**: All 8 presets are composed via `profiles.BuildLogger(ProfileSpec{...})` supporting `AppConfig`, `FileSpec.{FilePath,LogDir,MaxBytes,MaxBackups}`, and `AsyncDrainTimeout`/`DropAlertInterval` (also tunable via `local.<svc>.log_*` YAML keys).
*   **Probabilistic Sampling & Runtime Control**: Lock-free `math/rand/v2` sampling on levels below `WARNING`, paired with atomic `SetLevel`, `GetLevel`, `SetCallerSkip`, `SetSamplingRate`, and strict cold-path `ParseLevelStrict`.

---

## Ecosystem-Wide Logger Profiles

The logger provides 8 pre-packaged profiles engineered for specific operational environments:

| Profile | Config Binding | Target Use Case | IO Behavior | Format (File) | Caller Info (`CollectCallerInfo`) | Network Logs | **Log Drop Policy** |
| :--- | :---: | :--- | :--- | :--- | :---: | :--- | :--- |
| **Developer** | Optional | Local Coding | Synchronous | Human Text | **All levels (`true`)** | Disabled | **Never Drops** |
| **Standard** | **Yes** | Staging / Prod | Mixed (Sync File/Console + Async Net) | Human Text | **All levels (`true`)** | **Enabled** (Async 4096) | **Zero Local Loss** (Drops Net on Saturation) |
| **Cloud Native** | **Yes** | Kubernetes/Cloud | Fully Async | **JSON** | **All levels (`true`)** | **Enabled** (Async 8192) | **Best Effort** (Drops on Saturation) |
| **Audit** | **Yes** | Local Durable Audit | **Blocking (`fsync` + TCP)** | Human Text | **All levels (`true`)** | **Enabled** (**Blocking**) | **Local `fsync` / Blocks Socket Write (No Server-ACK)** |
| **High Perf** | **Yes** | High Load | Async Net (SafeSocket TCP) | *None* | **Errors only (`false`)** | **Enabled** (Async 16384) | **Best Effort** (Drops on Saturation) |
| **Async** | **Yes** | High Concurrency | Fully Async (Non-Blocking Caller) | Human Text | **Errors only (`false`)** | **Enabled** (Async 8192) | **Best Effort** (Drops All on Saturation) |
| **Minimal** | Optional | Simple CLIs | Async Console | *None* | **Errors only (`false`)** | Disabled | **Best Effort** (Drops Console) |
| **Notif Logger** | **Yes** | Real-time Apps | Fully Async | Human Text | **Errors only (`false`)** | **Enabled** (Async 8192) | **Local Reaction Queue** |

---

## 🛡️ Connection Resilience Strategies

`flexible-logger` configures `microservice-toolbox/go/pkg/conn_manager` policies per profile:

*   **Critical Strategy (`NetworkStrategyCritical`, Audit Profile)**: Indefinite retries (`MaxRetries: -1`, `200ms..10s` backoff, `5s` connect timeout) in `ModeIndefinite`. Blocks caller writes while reconnecting to `log-server`; local crash durability is guaranteed via per-write `fsync` (`SyncOnWrite`).
*   **Cloud Strategy (`NetworkStrategyCloud`, Cloud Native Profile)**: Indefinite retries (`200ms..5s` backoff, `2s` connect timeout) tuned for containerized pod boot ordering.
*   **Performance Strategy (`NetworkStrategyPerformance`, Standard / HighPerf / Async / RemoteNotifier)**: Non-blocking cold boot (`100ms..2s` backoff, `1s` connect timeout) with `liveCapWriter` endpoint refresh from `LiveConfig` on error/reconnect.

---

## Metadata Collection & Sampling Policy

*   **Static Metadata**: `ProcessID`, `ProcessName`, and `Hostname` are cached once at boot in `factory.CreateLogEngine` and embedded on every `LogEntry` at zero allocation cost.
*   **Dynamic Caller Discovery (`runtime.Caller`)**:
    *   **`Standard`, `CloudNative`, `Audit`, and `Developer` (`CollectCallerInfo: true`)**: Captures `Filename`, `FunctionName`, `LineNumber`, and `PathName` across all enabled levels.
    *   **`HighPerf`, `Async`, `NotifLogger`, and `Minimal` (`CollectCallerInfo: false`)**: Skips `runtime.Caller` on normal operational logs (`Debug`..`Warning`) to maximize throughput, and automatically activates `runtime.Caller` for **`ERROR` and `CRITICAL`** (`level >= LevelError`).
*   **Contextual Key-Value Metadata (`[meta: k=v]`)**: Intentionally owned by `universal-logger` (`UniLog.AddMetadata`/`SetMetadata`) to preserve zero-adapter drop-in parity between `flexible-logger` and foundation libraries (`safe-socket`, `distributed-config`, `microservice-toolbox`).
*   **Remote Handshake Identity**: Transmits `auto-hello:<transportID>` (preferring concrete `Common.Name` over logger filename while ignoring generic `"common"`), enabling verified X.509 CN / SPIFFE URI SAN binding on mTLS servers.

---

## 🚨 Throttled Buffer-Drop Alerting & Graceful Shutdown

1.  **Drop Accounting & Throttling**: Saturated `AsyncSink` or `RemoteNotifier` buffers drop newest entries, release pool ownership (`entry.Release()`), increment atomic `DroppedCount()`, emit a rate-limited canonical **`WARNING`** line to `os.Stderr` (`error_handler.ReportInternalWarning` / `ReportTransientReconnectWarning`), and dispatch at most one `#telegram` `NotifMessage` per `dropAlertInterval` (default 60s) via `dropNotifier`.
2.  **Bounded Shutdown Outcomes**: `Close()` atomically drains active enqueuers (`writeState`/`sendState`), closes the channel safely, and waits up to `drainTimeout` (default 2.0s), returning:
    *   `nil`: All buffered entries drained and downstream closed cleanly.
    *   `ErrDrainTimeoutAborted` / `ErrNotifierDrainTimeout`: Drain timed out, remaining entries fast-aborted, downstream interrupted, worker exited cleanly.
    *   `ErrWorkerShutdownStalled` / `ErrNotifierWorkerStalled`: Downstream writer ignored `Close()` past stop-grace; `Close()` returns promptly without hanging host shutdown.
