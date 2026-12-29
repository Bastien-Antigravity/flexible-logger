---
microservice: flexible-logger
type: testing
status: active
language: go
tags:
- '#service/flexible-logger'
- '#domain/observability'
- '#zone/3-fleet'
- '#type/testing'
- '#state/active'
---

# Testing Guide: flexible-logger

`flexible-logger` enforces the ecosystem **2-Zone Test Boundary**:
- **Zone 1 (Standalone Unit, Integration & Benchmarks inside `flexible-logger/`)**: 100% self-contained in single-repository GitHub Actions checkouts (`GOWORK=off`, zero sibling repo assumptions, all temp files and configs isolated under `t.TempDir()` + `CONFIG_PATH` / `LOG_DIR`).
- **Zone 2 (Cross-Repository Integration & Drop-In Scenarios in `sandbox-testing/02-Scenarios/go/`)**: Validates `flexible-logger` dropped directly into `safe-socket`, `distributed-config`, `microservice-toolbox`, and `universal-logger`, verifying SoC boundaries, caller stack parity, live `log_server` failover, SSoT Cap'n Proto alerts, and anti-recursion.

---

## 1. Zone-1 Go Core Verification (Standalone & Race Detector)

```bash
# Standalone vet, build & race-checked test suite (matches CI)
make verify-standalone

# Or explicitly:
GOWORK=off go vet ./...
GOWORK=off go test -v -race -count=1 ./...
```

### Package Coverage Map
- `src/models/`: Canonical 12-level `String()`, `ParseLevel()`, `ParseLevelStrict()`, `LogEntry` `sync.Pool` recycling, atomic `Retain`/`Release`, and double-release/post-zero-retain protection.
- `src/engine/`: Level filtering, all 11 severity helpers, lock-free `math/rand/v2` sampling, 0-arg literal `%` preservation & `"%s"` zero-alloc fast path, `Log()` vs helper caller stack parity, `SetCallerSkip`, structured `errors.Join` backpressure filtering, and concurrent stress under `-race`.
- `src/sink/`: `WriterSink` ownership & post-close error counting, `MultiSink` fan-out & `errors.Join`, lock-free `AsyncSink` `Write`/`Flush`/`Close` stress, `DropNewest` accounting (`DroppedCount()`), canonical `WARNING` drop diagnostics + throttled `#telegram` alerting, bounded drain timeout (`ErrDrainTimeoutAborted` vs `ErrWorkerShutdownStalled`), and `RollingFileWriter` rotation, rename-failure preservation, and `SyncOnWrite` (`fsync`).
- `src/serializers/`: Single-allocation `TextSerializer` byte-exact `watchdog-agent` column alignment, UTF-8 rune truncation, and CR/LF escaping; `JSONSerializer` Unix LF JSONL; `CapnpSerializer` 12-level SSoT roundtrips, >64KB payloads, empty-field pointer elision, and `msg.Release()` arena reuse.
- `src/notifier/`: `LocalNotifier` lock-synchronized queue bind/unbind safety; lock-free `RemoteNotifier` overflow accounting, throttled drop alerts, bounded drain/abort shutdown, and Cap'n Proto arena recycling.
- `src/error_handler/`: Canonical 8-column `WARNING`/`ERROR`/`CRITICAL` stderr diagnostics with cached host/PID metadata and CAS-throttled `ReportTransientReconnectWarning`.
- `src/helpers/`: Config-first `ResolveLogPath` 5-level precedence (`FilePath` -> `LogDir` -> `AppConfig` `local.<svc>.log_dir` / `local.log_dir` -> `LOG_DIR` -> `utils.GetBaseDir()/logs`) and executable stem fallback.
- `src/profiles/`: All 8 preset profiles (including nil-config resilience), `BuildLogger(ProfileSpec)`, `AuditLogger` emergency `os.TempDir()` fallback, `AppConfig` `LiveConfig` endpoint migration (`liveCapWriter`), and `common.tls_mode: strict` + `local.<svc>.tls` mTLS verification.
- `tests/`: End-to-end `TestPremium_*`, `TestLogServerConnection`, and `BenchmarkLogServerThroughput` against isolated loopback listeners.

---

## 2. Benchmarks (`-benchmem`)

```bash
# Run engine, serializer, and throughput benchmarks with allocation reporting
make bench

# Or target individual packages:
go test -run=^$ -bench=. -benchmem ./src/engine ./src/serializers
```

---

## 3. Zone-2 Cross-Repository Drop-In & Resilience Scenarios

From the workspace root:

```bash
# Drop-in replacement & SoC parity + resilience + SSoT protocol golden fixtures:
(cd sandbox-testing/02-Scenarios/go && go test -race -count=1 -v \
  -run 'TestFlexibleLoggerDropIn|TestSafeSocketLoggerDropIn|TestDistributedConfigLoggerDropIn|TestMicroserviceToolboxLoggerDropIn|TestLoggerResilience|TestGoldenProtocol|TestPhase1Hardening')

# Unified mechanical compliance, dead-code, debloat, architecture & toolbox audit:
./fleet.sh audit --repo flexible-logger
```
