---
microservice: flexible-logger
type: architecture
status: active
language: go
tags:
- '#service/flexible-logger'
- '#domain/observability'
- '#zone/3-fleet'
- '#type/architecture'
- '#state/active'
---

# Architecture: flexible-logger

`flexible-logger` is the Tier-2 pure-Go structured logging engine for the Bastien-Antigravity ecosystem. It owns the canonical 12-level severity taxonomy (`NOTSET=0` through `CRITICAL=11`), pooled `LogEntry` lifecycle management, lock-free asynchronous buffering, 8-column text / JSON / Cap'n Proto wire serializers, independent notification dispatch, and declarative profile assembly.

It maintains strict **Separation of Concerns (SoC)** with sibling Tier-2 repositories:
- **`flexible-logger` (Engine)**: Owns `LogEntry` pooling, canonical `Level` constants, `LogEngine`, `Sink` implementations, wire serializers, `LocalNotifier`/`RemoteNotifier`, and `ProfileSpec` pipeline assembly. Does **not** own key-value contextual `Metadata` maps, CGO shared libraries, CLI flag parsing, or service bootstrap.
- **`universal-logger` (Polyglot Facade & CGO Bridge)**: Wraps `flexible-logger` with thread-safe key-value `Metadata` (`[meta: k=v]`), dynamic config level subscriptions, and the `libunilog` C ABI v2 bridge for Python, Rust, C++, and VBA.
- **`microservice-toolbox` (Foundation SDK & Platform Schemas SSoT)**: Owns `AppConfig`, `conn_manager` (`NetworkManager`/`ManagedConnection`), `utils.GetBaseDir()`/`GetHostname()`, canonical platform Cap'n Proto schemas (`go/pkg/schemas/{logger,notifier}`), and the 11-level non-owning `Logger` interface satisfied directly by `flexible-logger` with zero adapters.

---

## 1. Layered Pipeline Topology

```text
+------------------------------------------------------------------------------+
|  Profiles & Declarative Builder (src/profiles/)                              |
|  BuildLogger(ProfileSpec{AppConfig, Console, File, Network, Notif})          |
|  Presets: Standard | Cloud | Audit | HighPerf | Async | Notif | Minimal | Dev|
|  - scopedAppConfigForTransport -> local.<svc>.tls + common.tls_mode (mTLS)   |
|  - liveCapWriter -> 0-alloc steady-state Write + LiveConfig endpoint refresh |
+--------------------------------------+---------------------------------------+
                                       |
                                       v
+------------------------------------------------------------------------------+
|  Core Engine & Factory (src/engine/, src/factory/, src/models/)              |
|  LogEngine (atomic Level, CallerSkip, SamplingRate; lock-free math/rand/v2)  |
|  - 0-arg & "%s" zero-alloc formatLogMessage fast path (literal '%' safe)     |
|  - LogEntry sync.Pool with atomic CAS Retain/Release underflow guards        |
|  - Canonical 12-level enum (src/models/level.go) + ParseLevelStrict          |
+---------------------+------------------------------------+-------------------+
                      |                                    |
                      v (All accepted levels)              v (level >= WARNING)
+-----------------------------------------------+   +--------------------------+
|  Sink Pipeline (src/sink/, src/serializers/)  |   | Notifier Subsystem       |
|  - MultiSink (fan-out + errors.Join)          |   | (src/notifier/)          |
|  - AsyncSink (100% lock-free writeState gate, |   | - LocalNotifier (RWMutex |
|    Drop-Newest, throttled WARNING + Telegram, |   |   channel lifecycle)     |
|    bounded drain timeout & fast abort)        |   | - RemoteNotifier (100%   |
|  - WriterSink (mutex-serialized io.Writer)    |   |   lock-free sendState,   |
|  - RollingFileWriter (size rotate, fsync opt) |   |   Cap'n Proto NotifierMsg|
|  - TextSerializer (single-buf, 1 alloc/op)    |   |   + msg.Release() arena  |
|  - JSONSerializer (Unix LF JSONL)             |   |   recycling)             |
|  - CapnpSerializer (SSoT LoggerMsg + Release) |   +--------------------------+
+-----------------------------------------------+
                      |
                      v (Internal sink/builder/rotation faults only)
+------------------------------------------------------------------------------+
|  Isolated Diagnostics (src/error_handler/fallback_logger.go)                 |
|  Canonical 8-column TextSerializer to os.Stderr with cached Host/PID:        |
|  WARNING (drops/reconnects/missing-cap) | ERROR (I/O) | CRITICAL (audit fail)|
+------------------------------------------------------------------------------+
```

```mermaid
flowchart LR
    Caller["Go Service / Foundation Lib / UniLog"] --> Engine["LogEngine (Atomic Level + rand/v2 + Pool)"]
    Engine --> Multi["MultiSink (errors.Join)"]
    Multi --> Console["ConsoleSink (stderr)"]
    Multi --> File["WriterSink -> RollingFileWriter"]
    Multi --> Async["AsyncSink (Lock-Free Atomic Gate)"]
    Async --> Net["WriterSink -> CapnpSerializer (SSoT)"]
    Net --> Live["liveCapWriter -> conn_manager (mTLS)"]
    Live --> LogSrv["log-server :9020 (auto-hello)"]
    Engine -- "level >= WARNING" --> Notif["LocalNotifier / RemoteNotifier"]
    Notif --> NotifSrv["notif-server :1026 (auto-hello)"]
    Async -. "Throttled Drop Alert (#telegram)" .-> Notif
```

---

## 2. Core Architectural Invariants

1. **Pure Drop-In Interface Parity & Foundation SoC (`FEAT-008`, `ADR-007`)**:
   - `interfaces.Logger` implements all 11 active canonical Printf-style methods (`Debug`, `Stream`, `Info`, `Logon`, `Logout`, `Trade`, `Schedule`, `Report`, `Warning`, `Error`, `Critical`) matching `safe-socket.Logger`, `distributed-config.Logger`, and `microservice-toolbox/go/pkg/logger.Logger` at compile time with zero wrapper adapters.
   - Foundation consumers never hold ownership of `Close()`, and `flexible-logger` deliberately omits `AddMetadata`/`SetMetadata` maps (owned by `universal-logger`).

2. **Lock-Free Asynchronous Hot Paths (`AsyncSink` & `RemoteNotifier`)**:
   - Both `AsyncSink` and `RemoteNotifier` use **zero `sync.Mutex`/`sync.RWMutex` fields** on steady-state write/notify paths.
   - An atomic 64-bit state word (`writeState`/`sendState`, high bit `1 << 63` as `closingBit` + 63-bit active enqueuer count) paired with a `writersDrained`/`sendersDrained` channel lets `Write()`/`Notify()` complete via lock-free CAS while guaranteeing `Close()` drains all in-flight enqueuers before closing the data channel (zero `send on closed channel` panics under `-race`).
   - Mutable callbacks (`onError`, `onDropAlert`, `dropCfg`), `conn`, and `drainTimeoutNs` use `atomic.Pointer` / `atomic.Int64`.

3. **Low-Allocation Serialization & Pool Ownership**:
   - `LogEntry` pooling (`models.EntryPool`) enforces atomic CAS `Retain`/`Release` underflow protection (`DoubleReleaseCount()`).
   - `LogEngine.logInternal` bypasses `fmt.Sprintf` completely when `len(args) == 0` (preserving literal `%` safely) or when `format == "%s"` with a single `string` argument (the exact call shape emitted by `universal-logger`).
   - `TextSerializer` formats directly into a single pre-sized `[]byte` buffer (`1 alloc/op`, zero `[]rune` allocations, exact `watchdog-agent/src/shipper/parser.go` column offsets `ts[0:33] host[34:46] svc[47:69] level[70:80] file[81:101] func[102:127] line[128:134] msg[135:]`).
   - `CapnpSerializer` and `RemoteNotifier.serialize` call `defer msg.Release()` to recycle `capnp.SingleSegment(nil)` arenas back into `capnp`'s internal pools and omit empty optional text pointers (zero-alloc null decoding in Rust `log-server`).

4. **Config-First Dynamism, `AppConfig` mTLS & Live Endpoint Failover (`FEAT-007`)**:
   - `src/helpers/paths.go` delegates base-directory discovery to `microservice-toolbox/go/pkg/utils.GetBaseDir()` and resolves log paths in strict priority order: `FileSpec.FilePath` -> `FileSpec.LogDir` -> `AppConfig` `local.<service>.log_dir` / `local.log_dir` -> `LOG_DIR` env -> `utils.GetBaseDir()/logs`. Zero `DOCKER_ENV`, zero hardcoded `/var/log/fleet`, and zero `"application"` fallbacks (mechanically enforced by `FLEXIBLE_LOGGER_ENV_OR_FALLBACK_LEAK`).
   - `src/profiles/common.go` binds `conn_manager.NewNetworkManager` directly to a transport-scoped `AppConfig` (`local.<service>.tls` + `common.tls_mode`) so mTLS (`tls-hello:<service>`) activates automatically on remote/strict targets, and wraps `ManagedConnection` in `liveCapWriter` to pick up `LiveConfig` endpoint updates on write/reconnect failure with zero steady-state overhead and without clobbering `OnLiveConfUpdate`.

5. **Canonical Internal Diagnostics (`src/error_handler/`)**:
   - Every internal logger diagnostic emits a canonical 8-column `TextSerializer` line to `os.Stderr` enriched with cached Hostname/PID: `WARNING` for buffer drops, transient reconnects, missing optional capabilities, and non-audit fallbacks; `ERROR` for genuine I/O, rotation, flush, and close faults; `CRITICAL` when both primary and emergency audit log files fail.

---

## 3. Measured Hot-Path Benchmarks (`-benchmem`)

Measured on `darwin/amd64` (`Intel Core i5-7360U @ 2.30GHz`, Go `1.25.8`, `go test -run=^$ -bench=. -benchmem ./src/engine ./src/serializers`):

| Benchmark | Latency | Memory / Op | Allocs / Op |
| :--- | :---: | :---: | :---: |
| `BenchmarkLogEngine_ZeroArgFastPath` | `647.2 ns/op` | `288 B/op` | `1 allocs/op` (mock copy) |
| `BenchmarkLogEngine_NoSampling` | `870.1 ns/op` | `322 B/op` | `3 allocs/op` |
| `BenchmarkLogEngine_AsyncSink` | `1,461 ns/op` | `366 B/op` | `3 allocs/op` |
| `BenchmarkTextSerializer` | `536.3 ns/op` | `352 B/op` | `1 allocs/op` (down from 24) |
| `BenchmarkJSONSerializer` | `2,432 ns/op` | `320 B/op` | `1 allocs/op` |
| `BenchmarkCapnpSerializer` | `4,674 ns/op` | `816 B/op` | `4 allocs/op` (down from 7) |

---

*Related Governance*: [[ADR-007-Flexible-Logger-Lock-Free-Hot-Paths-AppConfig-mTLS-And-Foundation-SoC]], [[FEAT-001-Log-Levels-Filtering]], [[FEAT-002-Sink-Strategies]], [[FEAT-003-Metadata-Enrichment]], [[FEAT-004-Object-Pooling]], [[FEAT-005-Independent-Notification]], [[FEAT-006-Network-Serialization]], [[FEAT-007-Declarative-Profiles-AppConfig-Resilience-And-Throttled-Alerts]], [[FEAT-008-Drop-In-Engine-SoC-And-Foundation-Parity]].
