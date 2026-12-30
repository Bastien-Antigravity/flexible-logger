---
microservice: flexible-logger
type: session-state
status: active
tags:
  - '#service/flexible-logger'
  - '#type/session-state'
  - '#state/active'
  - '#zone/3-fleet'
---

# AI Session State: flexible-logger

Mission-ID: MISSION-RC-HARDENING-FLEXIBLE-LOGGER-2026-12-28
Trace-ID: TRACE-RC-FLEXIBLE-LOGGER-001
Status: Release Candidate Verified

## 2026-12-28 — Release-Candidate Hardening (`ADR-007`, `FEAT-007`, `FEAT-008`)
- **Code Simplification & SoC**: Pruned 4 scratch `cmd/*` CLIs, `src/test_utils/mock_server.go`, `.dockerignore`, and unused `GetDefaultLogPath()`; migrated `TestLogServerConnection` & `BenchmarkLogServerThroughput` to `tests/integration_test.go`; delegated base-dir discovery to `microservice-toolbox/go/pkg/utils.GetBaseDir()`.
- **Foundation `AppConfig` mTLS & `LiveConfig` Failover**: Replaced manual `serverCap` parsing and nil-AppConfig `conn_manager` setup with transport-scoped `AppConfig` (`local.<svc>.tls` + `common.tls_mode`) and zero-overhead `liveCapWriter` dynamic endpoint refresh on reconnect while preserving `auto-hello:<service>`.
- **Lock-Free Hot Paths & Serializer Benchmarks**: Eliminated all mutexes in `AsyncSink` and `RemoteNotifier` (resolving the `DebloatSentinel` High finding), added 0-arg/`"%s"` zero-alloc formatting fast path + `math/rand/v2` sampling + `MultiSink` `errors.Join`, optimized `TextSerializer` (`5,770 -> 536 ns/op`, `24 -> 1 alloc/op`) and `CapnpSerializer` (`7,454 -> 4,674 ns/op`, `7 -> 4 allocs/op`, `msg.Release()` + empty-field elision).
- **Canonical Diagnostics & Dynamism Gate**: Standardized all internal stderr messages through canonical 8-column `error_handler` (`WARNING`/`ERROR`/`CRITICAL`), downgraded `AsyncSink.BufferOverflow` to `WARNING`, added `ParseLevelStrict`, added `FLEXIBLE_LOGGER_ENV_OR_FALLBACK_LEAK` in `08-Squad-Agent`, cleaned `.github/workflows/release.yml`, created root `ARCHITECTURE.md` & `TESTING.md`, and added Zone-2 `flexible_logger_dropin_test.go`.

## 2026-12-07 — Cold-Boot Transient Reconnect Warning Throttling
- Added `error_handler.ReportTransientReconnectWarning` (10s window, canonical `WARNING` level with suppressed repeat summary) and wired it into `profiles/` and `notifier/remote_notifier.go`.

### 2026-12-30 — `microservice-toolbox` RC2 Compatibility (`go vet copylocks` Fix)
- Replaced shallow struct copies (`*ac` / `*base`) in `src/profiles/common.go` with explicit field-wise `cloneAppConfigWithLocal` so `AppConfig`'s lock-free `atomic.Pointer[ConfigStatus]` is never copied by value under `go vet` (`GOWORK=off go vet && go test -race ./...` green).
