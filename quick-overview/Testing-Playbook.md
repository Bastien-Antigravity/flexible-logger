---
microservice: flexible-logger
type: testing
status: active
tags:
- '#ai/ignore'
- '#service/flexible-logger'
- '#domain/observability'
- '#zone/3-fleet'
- '#type/testing'
- '#state/active'
---
# Testing Playbook

This playbook outlines the testing architecture, validation strategies, and benchmarking protocols for the Flexible Logger library. See also the root [TESTING.md](../TESTING.md).

---

## Test Coverage Matrix

| Component | Category | Verification Focus |
| :--- | :--- | :--- |
| **LogEngine** | Unit | Filtering logic, all 11 severity helpers (`Debug`–`Critical`), 0-arg literal-`%` & `"%s"` fast path, lock-free `math/rand/v2` sampling, dynamic `SetLevel`/`SetCallerSkip`/`SetSamplingRate` concurrency under `-race`, unified caller depth parity, and `errors.Join` backpressure stderr suppression. |
| **Profiles** | Unit/Integration | All 8 preset profiles (including nil-config safety), declarative `BuildLogger(ProfileSpec)`, `AppConfig` `LiveConfig` endpoint migration (`liveCapWriter`), `common.tls_mode: strict` + `local.<svc>.tls` mTLS verification, blocking audit semantics, and emergency `os.TempDir()` fallback. |
| **Notifiers** | Unit | Alert thresholds (`WARNING`/`ERROR`/`CRITICAL`), `LocalNotifier` lock-synchronized unbind/close safety, lock-free `RemoteNotifier` `DroppedCount()`, throttled overflow warnings, bounded drain/abort shutdown, and Cap'n Proto arena recycling. |
| **Sinks** | Unit | `MultiSink` fan-out & `errors.Join`, `WriterSink` ownership & post-close error counting, lock-free `AsyncSink` concurrent `Write`/`Flush`/`Close` stress, canonical `WARNING` drop alerting + `#telegram` throttling, bounded drain timeout, and `RollingFileWriter` rotation + rename-failure preservation + `SyncOnWrite`. |
| **Serializers** | Unit | Single-allocation `TextSerializer` byte-exact `watchdog-agent` column alignment, UTF-8 rune truncation, and CR/LF escaping; `JSONSerializer` Unix LF; `CapnpSerializer` 12-level SSoT roundtrips, >64KB large payloads, empty-field pointer elision, and `msg.Release()` reuse. |
| **Helpers & Models** | Unit | Config-first 5-level `ResolveLogPath` precedence (`FilePath` -> `LogDir` -> `AppConfig` -> `LOG_DIR` -> `utils.GetBaseDir()/logs`), `ParseLevelStrict`, and `LogEntry` pool double-release / post-zero-retain protection. |
| **Error Handler** | Unit | Canonical 8-column `WARNING`/`ERROR`/`CRITICAL` stderr diagnostics with cached Hostname/PID and CAS-throttled `ReportTransientReconnectWarning`. |
| **Zone-2 Drop-In** | Cross-Repo Scenario | `sandbox-testing/02-Scenarios/go/flexible_logger_dropin_test.go`: zero-adapter drop-in into `safe-socket`, `distributed-config`, `microservice-toolbox`, and `universal-logger`; metadata/lifecycle SoC; live endpoint failover; independent Cap'n Proto alerts; anti-recursion (`< 40` frames). |

---

## Executing the Verification Playbook

### 1. Standalone Vet, Build & Race Suite (Matches CI)
```bash
make verify-standalone
```

### 2. Full Workspace Race Suite
```bash
make test
```

### 3. Hot-Path Benchmarks (`-benchmem`)
```bash
make bench
```
Measures `ns/op`, `B/op`, and `allocs/op` across `BenchmarkLogEngine_ZeroArgFastPath`, `BenchmarkLogEngine_NoSampling`, `BenchmarkLogEngine_AsyncSink`, `BenchmarkTextSerializer`, `BenchmarkJSONSerializer`, `BenchmarkCapnpSerializer`, and `BenchmarkLogServerThroughput` (`tests/integration_test.go`).

### 4. Zone-2 Cross-Repository Drop-In & Resilience Scenarios
From the workspace root:
```bash
(cd sandbox-testing/02-Scenarios/go && go test -race -count=1 -v \
  -run 'TestFlexibleLoggerDropIn|TestLoggerResilience|TestGoldenProtocol|TestPhase1Hardening')
```

### 5. Mechanical Compliance, Dead-Code & Debloat Audit
From the workspace root:
```bash
./fleet.sh audit --repo flexible-logger
```

---

## Continuous Integration Quality Gates

1. **Fleet CI (`.github/workflows/ci.yml` -> `master-ci.yml@develop`)**: Enforces `gofmt -l`, Go `1.25.8` parity, zero local `replace` directives, `GOWORK=off go mod verify`, `GOWORK=off go build ./...`, and `GOWORK=off go test -v -race ./...`.
2. **Pure-Go Release Gate (`.github/workflows/release.yml`)**: Verifies `VERSION.txt == v*` tag parity across Linux, macOS, and Windows, runs `gofmt`, `go vet`, `go test -race -count=1 ./...`, and benchmark smoke checks before publishing the GitHub Release manifest.
