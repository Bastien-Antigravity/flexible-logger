---
microservice: flexible-logger
type: architecture
status: active
tags:
- '#ai/ignore'
- '#service/flexible-logger'
- '#domain/observability'
- '#zone/3-fleet'
- '#type/architecture'
- '#state/active'
---
# Architecture Overview

This document describes the high-level design, data flows, and key internal components of the Flexible Logger.

## Data Flow

```mermaid
flowchart TD
    %% Styles
    classDef core fill:#e3f2fd,stroke:#1565c0,stroke-width:2px,color:#0d47a1;
    classDef sink fill:#e8f5e9,stroke:#2e7d32,stroke-width:2px,color:#1b5e20;
    classDef net fill:#fff8e1,stroke:#fbc02d,stroke-width:2px,color:#f57f17;
    classDef alert fill:#ffebee,stroke:#c62828,stroke-width:2px,color:#b71c1c;
    classDef pool fill:#f3e5f5,stroke:#8e24aa,stroke-width:2px,stroke-dasharray: 5 5,color:#4a148c;

    %% Application Node Styling
    style App fill:#37474f,stroke:#263238,stroke-width:3px,color:#ffffff

    %% Nodes
    App[Application] -->|LogEntry| Engine(LogEngine):::core
    
    subgraph Core [Core Processing]
        direction TB
        Engine -->|Filter & rand/v2 Sample| Decision{Level Check}:::core
        Decision -- "Rejected" --> Drop((Drop/Pool)):::pool
        Decision -- "Accepted" --> Sinks[Sink Interface]:::core
        
        %% Pool Cycle
        Drop -.-> Pool[(Sync.Pool)]:::pool
        Pool -.-> Engine
    end
    style Core fill:#edf7ff,stroke:#82b1ff,stroke-width:2px,color:#0d47a1
    
    subgraph SinksPipe [Sinks Pipeline]
        direction TB
        Sinks --> Multi["MultiSink (errors.Join)"]:::sink
        Multi --> Console[ConsoleSink]:::sink
        Multi --> File["WriterSink (RollingFileWriter)"]:::sink
        Multi --> Async["AsyncSink (Lock-Free Atomic Gate)"]:::sink
    end
    style SinksPipe fill:#f1f8e9,stroke:#aed581,stroke-width:2px,color:#33691e
    
    subgraph AsyncNet [Async Network]
        direction TB
        Async -- Channel --> Worker([Worker Goroutine]):::net
        Async -. "Throttled Drop Alert (WARNING + Telegram)" .-> Notifier
        Worker --> NetSink["WriterSink (Network)"]:::net
        NetSink --> Serializer["Cap'n Proto Serializer (SSoT + msg.Release)"]:::net
        Serializer --> LiveCap["liveCapWriter -> ManagedConnection (AppConfig mTLS)"]:::net
        LiveCap --> Socket["SafeSocket / auto-hello"]:::net
    end
    style AsyncNet fill:#fffde7,stroke:#fff176,stroke-width:2px,color:#f57f17
    
    subgraph Notif [Notifications]
        direction TB
        Engine -. "Warning/Error/Critical" .-> Notifier[Notifier Interface]:::alert
        Notifier -- "Remote" --> Remote["RemoteNotifier (Lock-Free)"]:::alert
        Notifier -- "Local" --> Local[LocalNotifier]:::alert
        Remote -- Channel --> NotifWorker([Notifier Worker]):::alert
        NotifWorker --> NotifConn["liveCapWriter (auto-hello + mTLS)"]:::alert
        Local -- "Go Channel" --> App
    end
    style Notif fill:#ffebee,stroke:#ffcdd2,stroke-width:2px,color:#b71c1c
```

## Key Components

### 1. LogEngine (Core)
The central entry point for all logging calls:
*   **Printf-style API with Zero-Alloc Fast Path**: Methods accept `(format string, args ...any)`, skipping `fmt.Sprintf` completely for 0-arg calls (preserving literal `%` safely) and single-string `"%s"` calls (emitted by `universal-logger`).
*   **Pooling**: Leverages `sync.Pool` with atomic CAS `Retain`/`Release` underflow protection (`DoubleReleaseCount()`) to recycle `LogEntry` structures.
*   **Filtering & Lock-Free Sampling**: Checks atomic log levels before formatting or pool acquisition and applies lock-free `math/rand/v2` probabilistic sampling on levels below `WARNING`.
*   **Metadata Enrichment**: Embeds startup-cached `ProcessID`, `ProcessName`, and `Hostname` at zero runtime cost, while capturing caller details via `runtime.Caller` based on profile (`CollectCallerInfo`) or severity (`level >= ERROR`). Arbitrary key-value metadata maps (`[meta: k=v]`) are intentionally owned by `universal-logger`, keeping `flexible-logger` focused and adapter-free.

### 2. Sinks Pipeline
All logs flow from `LogEngine` through standard sink pipelines:
*   **`WriterSink`**: Wraps standard `io.Writer` destinations (Console, `RollingFileWriter`, or `liveCapWriter`). Serializes entries via single-allocation `TextSerializer` (`1 alloc/op`), `JSONSerializer`, or SSoT `CapnpSerializer` (`msg.Release()`).
*   **`AsyncSink`**: Decouples caller goroutines from blocking I/O using a **100% lock-free** atomic `writeState` enqueue/shutdown gate and bounded Go channel.
    *   **Drop Policy**: Drops newest incoming logs on buffer saturation (`DropNewest`), immediately recycling memory via `entry.Release()` and incrementing `DroppedCount() uint64`.
    *   **Throttled Alerting**: Emits a canonical `WARNING` line via `error_handler.ReportInternalWarning` (never `ERROR`) and an aggregated `#telegram` alert (default 60s window) through `dropNotifier`.
    *   **Bounded Drain Timeout & Fast Abort**: On `Close()`, drains in-flight writers via `writeState`, closes the channel safely, and enforces a configurable drain timeout (default 2.0s), distinguishing clean drain (`nil`), confirmed abort (`ErrDrainTimeoutAborted`), and uninterruptible stalled downstream sinks (`ErrWorkerShutdownStalled`).
*   **`MultiSink`**: Fans out entries across multiple child sinks with atomic reference counting and structured `errors.Join`.

### 3. Foundation Integration (`AppConfig`, `conn_manager`, Schemas SSoT)
*   **Transport-Scoped `AppConfig` & mTLS**: `profiles.BuildLogger` resolves `log_server` and `notif_server` via `AppConfig.GetListenAddr`, propagates `local.<svc>.tls` and `common.tls_mode` into `conn_manager.NewNetworkManager`, and wraps `ManagedConnection` in `liveCapWriter` so endpoints migrate dynamically on `LiveConfig` changes while preserving `auto-hello:<service>`.
*   **Base-Dir Delegation**: `src/helpers/paths.go` delegates base directory lookup to `microservice-toolbox/go/pkg/utils.GetBaseDir()` with config-first `ResolveLogPath` precedence (`FilePath` -> `LogDir` -> `AppConfig local.<svc>.log_dir` / `local.log_dir` -> `LOG_DIR` -> `GetBaseDir()/logs`).
*   **Canonical Wire Schemas (SSoT)**: Consumes `logger.capnp` and `notifier.capnp` directly from `microservice-toolbox/go/pkg/schemas/{logger,notifier}`.

### 4. Notifiers Subsystem
A dedicated pathway for high-importance telemetry (`WARNING`, `ERROR`, `CRITICAL`):
*   **`RemoteNotifier`**: Lock-free atomic send/shutdown gate streaming canonical Cap'n Proto `NotifierMsg` frames (with `msg.Release()` arena recycling) over `auto-hello:<service>` to `notif-server` with throttled drop warnings and bounded drain/abort shutdown.
*   **`LocalNotifier`**: Pipes alerts to caller-owned Go channels in-process using non-blocking sends synchronized under `sync.RWMutex`, preventing `send on closed channel` panics on unbind/close.
