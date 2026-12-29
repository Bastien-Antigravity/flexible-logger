---
microservice: flexible-logger
type: general
status: active
tags:
- '#ai/ignore'
- '#service/flexible-logger'
- '#domain/observability'
- '#zone/3-fleet'
- '#type/general'
- '#state/active'
---
# General & Miscellaneous Guidelines

This document contains fallback diagnostic semantics, tag taxonomies, and operational FAQs for the Flexible Logger library.

---

## 🚨 Internal Diagnostics & Fallback Logger

To prevent infinite recursive loops (where logging an error causes another error inside the logger itself), all internal diagnostics route through an isolated fallback path directly to `os.Stderr`:

### 1. Canonical 8-Column Fallback Path (`src/error_handler/fallback_logger.go`)
*   Every internal diagnostic is formatted through the shared `TextSerializer` into the exact canonical 8-column layout (UTC nanosecond timestamp, cached `Hostname`, subsystem `LoggerName`, canonical severity level, and `[metadata: pid=... pname=...]`) and written directly to `os.Stderr`.
*   **`WARNING` (`ReportInternalWarning`, `ReportTransientReconnectWarning`)**: Recoverable anomalies — `AsyncSink.BufferOverflow`, `RemoteNotifier.BufferOverflow`, transient `ModeNonBlocking` reconnects (`10s` CAS throttle window), missing optional `log_server`/`notif_server` capabilities, non-audit file open warnings, and console fallbacks. Because these emit canonical `WARNING` (`9`), `watchdog-agent` does **not** ship them to TimescaleDB as `ERROR` incidents.
*   **`ERROR` (`ReportInternalError`)**: Genuine internal I/O, rotation, flush, sink write, or close failures (`level 10`).
*   **`CRITICAL` (`ReportInternalCritical`)**: Unrecoverable audit subsystem failure where both the primary audit file and `os.TempDir()/emergency_audit.log` fail to open (`level 11`).
*   Expected non-blocking buffer drops (`sink.ErrBufferFull`) and unbound local notification queues (`notifier.ErrNoLocalQueue`) are suppressed from per-message `INTERNAL ERROR` storms and surfaced via `DroppedCount()` and throttled `WARNING` alerts.

---

## 🏷️ Ecosystem Tag Taxonomy

All observability documents and log-aggregation filters in the Bastien-Antigravity fleet rely on standard tags:

*   **Service Core Tag**: `#service/flexible-logger`
*   **Observability Domain**: `#domain/observability`
*   **Ecosystem Tier**: `#zone/3-fleet`

---

## 🛠️ Frequently Asked Questions (FAQ)

### How do endpoints update if `log-server` or `notif-server` moves to a new host or port?
When built with `AppConfig` or `*distributed_config.Config`, network sinks and `RemoteNotifier` wrap `conn_manager.ManagedConnection` in `liveCapWriter`. On any write or reconnect failure, `liveCapWriter` reads the latest address from `AppConfig.GetListenAddr` (backed by lock-free `LiveConfig`) and calls `mc.UpdateEndpoint(host, port)` while preserving `auto-hello:<service>` and mTLS credentials — with zero steady-state overhead and without clobbering `OnLiveConfUpdate`.

### Can the logger block my application main thread?
*   **Audit Profile**: Yes, by design. Enforces synchronous local `fsync` (`SyncOnWrite`) disk writes and blocking `ModeIndefinite` TCP writes (note: remote `log-server` delivery is a one-way stream without per-record application ACKs).
*   **Standard Profile**: Synchronous on local destinations (Console + local File) and lock-free asynchronous on network streaming.
*   **CloudNative / HighPerf / Async / Minimal / NotifLogger**: Fully asynchronous on the caller path via lock-free atomic `AsyncSink` buffers (`DropNewest` on saturation).

### What happens during shutdown if a downstream network sink hangs?
`AsyncSink.Close()` and `RemoteNotifier.Close()` atomically drain active enqueuers, close their channels safely, and enforce a configurable `drainTimeout` (default `2.0s`, tunable via `ProfileSpec.AsyncDrainTimeout` or `local.<svc>.log_drain_timeout_ms`). On timeout, remaining queued entries are fast-aborted and `Close()` returns `ErrDrainTimeoutAborted` (worker exited cleanly) or `ErrWorkerShutdownStalled` (uninterruptible downstream writer) without hanging shutdown.

### How are buffer drops monitored without flooding Telegram or TimescaleDB?
Drops increment lock-free `DroppedCount() uint64`. An atomic CAS rate-limiter emits at most **one** canonical `WARNING` to `os.Stderr` and **one** `#telegram` `NotifMessage` per `dropAlertInterval` (default `60s`, tunable via `ProfileSpec.DropAlertInterval` or `local.<svc>.log_drop_alert_sec`) containing the drop count in that window and cumulative drops.

### What happens if the configured audit log directory cannot be opened?
`NewAuditLogger` emits a canonical `ERROR` diagnostic (`AuditFile.Open`) and immediately falls back to an `fsync`-enabled `filepath.Join(os.TempDir(), "emergency_audit.log")`. If the emergency file also fails to open, it emits a canonical `CRITICAL` diagnostic (`AuditFile.EmergencyFallback`) and falls back to console output without crashing the host process.
