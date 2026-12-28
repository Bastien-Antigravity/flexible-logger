---
microservice: flexible-logger
type: note
status: active
tags:
- '#service/flexible-logger'
- '#domain/observability'
- '#type/note'
- '#state/active'
- '#zone/3-fleet'
---

# TODO: flexible-logger

## ✅ Completed RC Hardening & Multi-Service Scenarios (2026-12-28)
- [x] **Lock-Free `AsyncSink` & `RemoteNotifier` Hot Paths (`ADR-007`)**: Replaced `sync.RWMutex`/`sync.Mutex` on `Write()`/`Notify()`/`Close()` with lock-free atomic `writeState`/`sendState` (`closingBit` + in-flight enqueuer drain), `atomic.Pointer` callbacks & connection handles; eliminated the `DebloatSentinel` `[High] Concurrency Bloat` finding at `remote_notifier.go` (0 findings).
- [x] **Engine & Serializer Hot-Path Optimizations (`ADR-007`)**: Added 0-arg (literal `%` safe) & `"%s"` zero-alloc formatting fast path in `LogEngine`, switched sampling to lock-free `math/rand/v2`, converted `MultiSink` to `errors.Join`, reduced `TextSerializer` from `24 -> 1 alloc/op` (`5,770 -> 536 ns/op`), and added `defer msg.Release()` + empty-field pointer elision in `CapnpSerializer` & `RemoteNotifier.serialize` (`7 -> 4 allocs/op`, `-58% B/op`).
- [x] **Foundation Wiring, `AppConfig` mTLS & `LiveConfig` Endpoint Failover (`FEAT-007`)**: Deleted manual `serverCap`/`resolveServerCap`/`publicIPPtr`; bound `conn_manager.NewNetworkManager` to transport-scoped `AppConfig` (`local.<svc>.tls` + `common.tls_mode`) with `liveCapWriter` dynamic endpoint refresh on reconnect; delegated base-dir discovery to `microservice-toolbox/go/pkg/utils.GetBaseDir()` with config-first `ResolveLogPath` and `ParseLevelStrict`.
- [x] **Canonical 8-Column Diagnostics & Pure Dynamism Gate**: Routed all internal diagnostics (including `builder.go`, `rolling_file.go`, and `AsyncSink.BufferOverflow` downgraded to `WARNING`) through `error_handler` with cached Hostname/PID; pruned 4 scratch `cmd/*` CLIs, `src/test_utils/`, `.dockerignore`, and `GetDefaultLogPath()`; added `FLEXIBLE_LOGGER_ENV_OR_FALLBACK_LEAK` compliance gate in `08-Squad-Agent`; cleaned `.github/workflows/release.yml` to pure-Go verification; added root `ARCHITECTURE.md` & `TESTING.md`.
- [x] **Zone-2 Drop-In Replacement & SoC Scenarios (`FEAT-008`, `sandbox-testing/02-Scenarios/go/flexible_logger_dropin_test.go`)**:
  - [x] `TestFlexibleLoggerDropIn_FoundationSoCCallerParityAndLifecycleIsolation`: Proves direct 11-level drop-in across `safe-socket`, `distributed-config`, `microservice-toolbox`, and `universal-logger`, strict metadata/lifecycle SoC, caller stack attribution, and literal-`%` safety.
  - [x] `TestFlexibleLoggerDropIn_LiveEndpointFailoverCapnpAlertsAndAntiRecursion`: Proves `ProfileSpec.AppConfig` local log dir, live `log_server` endpoint failover, SSoT `LoggerMsg` + `NotifierMsg` Cap'n Proto delivery, and `< 40` frame anti-recursion across 100 transfers + 100 config reads.
- [x] **Resilience & Alerting Scenarios (`FEAT-007`, `sandbox-testing/02-Scenarios/go/logger_resilience_and_alerts_test.go`)**:
  - [x] `TestLoggerResilience_ThrottledTelegramDropAlert`: Saturate `AsyncSink` buffer -> assert <= 1 warning alert per throttle window tagged `telegram` with accurate `DroppedCount()`.
  - [x] `TestLoggerResilience_CanonicalSchemaRoundtrip`: Canonical SSoT Cap'n Proto roundtrip fidelity.
  - [x] `TestLoggerResilience_BoundedDrainTimeoutShutdown`: Bounded shutdown drain timeout without hangs or leaked goroutines.

## ✅ Previously Completed
- [x] **RollingFileWriter Rename-Failure Safety & TextSerializer Newline Escaping (`src/sink/rolling_file.go`, `src/serializers/text_serializer.go`)**: Prevented `rotate()` from truncating active logs on `os.Rename` errors and escaped `\r`/`\n` in `TextSerializer` messages.
- [x] **Canonical SSoT Cap'n Proto Schemas**: Migrated `flexible-logger`, `notif-server`, and `log-server` to `microservice-toolbox/go/pkg/schemas/{logger,notifier}` and deleted duplicate local schemas.
- [x] **Unified Caller Stack Depth (`Log` vs. Helper Parity)**: Unified `LogEngine.Log()` and all 11 severity helper methods through `logInternal()` for identical caller `Filename` and `FunctionName` attribution.
- [x] **Hardened `LogEntry` Pool Ownership & `LocalNotifier` Channel Lifecycle**: Added atomic CAS underflow guards (`DoubleReleaseCount()`) and `sync.RWMutex` send/unbind synchronization.
- [x] **Audit Reliability**: Implemented `MultiSink` + `SyncOnWrite` (`fsync`) + `os.TempDir()/emergency_audit.log` fallback for `NewAuditLogger`.
