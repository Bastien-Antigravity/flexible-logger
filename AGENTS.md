---
microservice: flexible-logger
type: rules
status: active
tags:
- '#service/flexible-logger'
- '#domain/observability'
- '#type/rules'
- '#state/active'
- '#zone/3-fleet'
---

# AGENTS.md: flexible-logger

## Service Mission & Architecture Role
`flexible-logger` is the Tier-2 pure-Go structured logging engine for the Bastien-Antigravity ecosystem, providing canonical 12-level severity constants, pooled `LogEntry` dispatch, lock-free asynchronous sinks, wire serializers (8-column Text, JSONL, SSoT Cap'n Proto), independent notifiers, and declarative profile assembly for `universal-logger`, foundation libraries, and standalone Go components.

- **Ecosystem Role**: Tier-2 Pure-Go Logging Engine & Canonical Level Source of Truth.
- **Separation of Concerns**:
  - Owns `Level` (`0..11`), `LogEntry` pooling, `LogEngine`, `Sink`s, `Serializer`s, `Notifier`s, and `ProfileSpec` assembly.
  - Does **not** own key-value contextual `Metadata` maps or CGO FFI bindings (owned by `universal-logger`), nor CLI flag parsing / `conn_manager` / `AppConfig` / platform `.capnp` schemas (owned by `microservice-toolbox`).
- **Interfaces**: Directly satisfies `safe-socket.Logger`, `distributed-config.Logger`, `microservice-toolbox/go/pkg/logger.Logger`, and `universal-logger` with zero adapters.
- **Configuration Link**: `standalone.yaml -> ../docker-deployment/modes/local/config/native.yaml`

## Key Build & Test Commands
```bash
# Standalone vet, build & race-checked unit/integration suite (matches CI)
make verify-standalone

# Workspace race tests
make test

# Hot-path benchmarks (-benchmem)
make bench
```

## AI Development & Integration Guidelines
1. **Interface Compliance**: Ensure logger structs fulfill the canonical 11-active-level Printf-style contract (`Debug`, `Stream`, `Info`, `Logon`, `Logout`, `Trade`, `Schedule`, `Report`, `Warning`, `Error`, `Critical`) with zero `AddMetadata` leakage.
2. **Never Crash Host in Logger**: Never call `os.Exit(1)` or raw `fmt.Fprintf(os.Stderr, ...)` inside logger constructors, builders, or sinks. Route all internal diagnostics through canonical 8-column `src/error_handler` helpers (`ReportInternalWarning`, `ReportTransientReconnectWarning`, `ReportInternalError`, `ReportInternalCritical`).
3. **Lock-Free Hot Paths & Pool Ownership**: Keep `AsyncSink.Write`, `RemoteNotifier.Notify`, `LogEngine` level/sampling/0-arg formatting, and `liveCapWriter` happy-path writes mutex-free. Every `Sink.Write` MUST consume one `LogEntry` reference via `entry.Release()` on all paths; fan-out or async handoff MUST call `entry.Retain()` beforehand. Always `defer msg.Release()` on `capnp.SingleSegment(nil)` messages.
4. **Rust Log-Server & Watchdog Shipper Format Parity**: `TextSerializer` must strictly preserve the fixed-width 8-column layout (`ts[0:33]`, `host[34:46]`, `logger[47:69]`, `level[70:80]`, `file[81:101]`, `func[102:127]`, `line[128:134]`, `msg[135:]`, `[metadata: ...]`) with single-buffer allocation and UTF-8 rune alignment.
5. **AppConfig-First Dynamism & Mechanical Gate (`FLEXIBLE_LOGGER_ENV_OR_FALLBACK_LEAK`)**: Bind `conn_manager` to transport-scoped `AppConfig` (`local.<svc>.tls` + `common.tls_mode` + `LiveConfig` endpoint refresh via `liveCapWriter`). Resolve log paths via `helpers.ResolveLogPath` delegating base-dir discovery to `microservice-toolbox/go/pkg/utils.GetBaseDir()`. Never read `DOCKER_ENV`, `STRICT_LOGGER`, `CONTAINER`, `BASTIEN_TLS_*`, or hardcode `/var/log/fleet`, `127.0.0.1`, or `"application"` fallbacks (only `LOG_DIR` in `src/helpers/paths.go` is permitted).
6. **Canonical Platform Schemas SSoT**: Consume `logger.capnp` and `notifier.capnp` exclusively from `microservice-toolbox/go/pkg/schemas/{logger,notifier}`. Never duplicate schemas locally.
7. **Throttled Buffer-Drop Alerting Invariant**: Saturated async buffers drop newest entries (`entry.Release()`, `DroppedCount()`), emit canonical `WARNING` via `error_handler.ReportInternalWarning` (never `ERROR`), and dispatch rate-throttled `#telegram` alerts via `dropNotifier`.
8. **Header Ritual & Dividers**: All Go source files MUST begin with the Triple-Block header (`ESSENTIAL PROCESS`, `DATA FLOW`, `KEY PARAMETERS`), follow 4-block imports, and separate exported functions/methods with 77-dash dividers (`// -----------------------------------------------------------------------------`).
