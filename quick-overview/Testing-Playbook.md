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

This playbook outlines the testing architecture, validation strategies, mock infrastructure, and benchmarking protocols for the Flexible Logger library.

---

## Test Coverage Matrix

| Component | Category | Verification Focus |
| :--- | :--- | :--- |
| **LogEngine** | Unit | Filtering logic, all 11 severity helpers (`Debug`–`Critical`), metadata enrichment, `sync.Pool` lifecycle, dynamic `SetLevel`/`SetCallerSkip`/`SetSamplingRate` concurrency under `-race`, unified caller depth parity, and expected backpressure/unbound-queue stderr suppression. |
| **Profiles** | Unit/Integration | Correct instantiation of all 8 profiles, nil-config safety, blocking audit semantics, emergency `os.TempDir()` file fallback, and throttled drop notifier wiring. |
| **Notifiers** | Unit | Triggering alert channels for Warning/Error/Critical levels, `LocalNotifier`/`RemoteNotifier` `DroppedCount()` overflow accounting, dead-worker `closed` guard, and local/remote channel piping. |
| **Sinks** | Unit | Data routing (`MultiSink`), writing to writers, async queue management, `RollingFileWriter` rename-failure active-log preservation, bounded drain timeout (`Close()`), and throttled Telegram drop alerts. |
| **Serializers** | Unit | Round-trip fidelity of canonical SSoT Cap'n Proto (`microservice-toolbox`) and JSON serialization across all 12 log levels, plus 8-column `TextSerializer` CR/LF newline escaping. |
| **Concurrency** | Integration | Race condition testing in asynchronous logging paths using the `-race` detector. |
| **Network Resilience** | Integration | Connectivity to mock servers, automatic reconnection logic, backoff strategies. |
| **Performance** | Benchmark | Throughput and allocation verification (`go test -bench=. -benchmem`) for low-allocation pooling and serializer budgets. |
| **Error Handling** | Unit | Graceful reporting of internal failures (sink/notifier closure errors) via `error_handler`. |

---

## Test Categories

To ensure extreme reliability and memory-safety, the test suite covers five core categories:

1.  **Engine Logic**: Validates log level filtering, metadata enrichment pipelines, and internal pool retrieval mechanics.
2.  **Sinks & Notifiers**: Assures accurate packet routing to OS stdout, local files, and remote network destinations.
3.  **Serialization**: Guarantees low-allocation, high-fidelity mapping of log structures to Cap'n Proto binary, JSON, and 8-column text formats.
4.  **Network Resilience**: Verifies connection strategies, backoff timers, and profile-specific retry presets (Standard, Critical, Performance).
5.  **Concurrency & Race Conditions**: Stress-tests non-blocking asynchronous channels and synchronization patterns under severe thread contention.

---

## Three-Tier Testing Strategy

```mermaid
flowchart TD
    %% Styling
    classDef unit fill:#e8f5e9,stroke:#2e7d32,stroke-width:2px,color:#1b5e20;
    classDef integration fill:#e3f2fd,stroke:#1565c0,stroke-width:2px,color:#0d47a1;
    classDef perf fill:#fff8e1,stroke:#fbc02d,stroke-width:2px,color:#f57f17;

    Unit[Isolated Unit Tests]:::unit
    Integration[Cooperative Integration Tests]:::integration
    Verification[Verification & Benchmarks]:::perf

    Unit -->|Table-Driven| ProfilesTest[profiles_test.go]:::unit
    Unit -->|Mocks| EngineTest[log_engine_test.go]:::unit

    Integration -->|Config Sync| DistributedConfig[distributed-config Mapping]:::integration
    Integration -->|Resilience| ConnectionResilience[conn_manager Integration]:::integration

    Verification -->|GC Pressure| GoBench[Go Benchmark Suite]:::perf
    Verification -->|Mock Servers| MockInfra[mock_server.go TCP Sinks]:::perf
    Verification -->|Integration Tests| PremiumVerify[tests/integration_test.go]:::perf
```

### 1. Unit Testing (Isolated)
Unit tests isolate logical packages and components, avoiding true I/O wait times:
*   **Table-Driven Testing**: We leverage standard Go table-driven patterns to boot and verify various configuration blocks inside one continuous sweep.
*   **Engine & Profile Verification**: [profiles_test.go](src/profiles/profiles_test.go) and [log_engine_test.go](src/engine/log_engine_test.go) verify standard profiles, custom logging methods, and level filtering mechanisms.
*   **In-Process Reactions**: Tests like `TestNotifLogger_LocalQueue` verify that errors are correctly piped to internal Go notification queues without leaking memory.

### 2. Integration Testing (Cooperative)
Integration tests verify proper coordination between the logger and the wider microservices ecosystem:
*   **Ecosystem Integrations**: Assures standard key mapping and configuration syncing via the `distributed-config` library.
*   **Resilience and Backoffs**: Tests how logger sinks react to connection closures, network interruptions, and recovery sweeps driven by the `microservice-toolbox` networking manager.

### 3. Verification & Benchmarking
*   **Low-Allocation Benchmarking**: Measures `ns/op`, `B/op`, and `allocs/op` via `go test -bench=. -benchmem ./src/engine ./src/serializers` (`BenchmarkLogEngine_NoSampling`, `BenchmarkLogEngine_AsyncSink`, `BenchmarkTextSerializer`, `BenchmarkJSONSerializer`, `BenchmarkCapnpSerializer`).
*   **Ecosystem Mocking**: Employs in-memory, thread-safe mock servers to simulate heavy backpressure and connectivity drops.

---

## Specialized Test Infrastructure

### 1. Log Server Connectivity Tool
*   **Path**: `cmd/test-log-server/main.go`
*   **Role**:
    *   Acts as a standalone networking validation client resolved via `distributed_config.New("standalone")` (`CONFIG_PATH` or `standalone.yaml`) to inspect connectivity against active log servers.
    *   Accompanied by a complete `connection_test.go` suite using isolated temp configs to measure integration behavior and throughput under varying network topologies.

### 2. Mock Infrastructure
*   **Path**: `src/test_utils/mock_server.go`
*   **Role**:
    *   **`StartMockServer`**: Spins up lightweight, local TCP listeners that discard incoming frames immediately.
    *   Provides thread-safe instrumentation to assert payload delivery, preventing "connection refused" blockages in closed pipelines (like local sandboxes or remote GitHub Actions runners) without requiring external dependencies.

---

## Executing the Verification Playbook

Run the following commands from the project root to trigger the local verification playbook:

### 1. Standard Unit Testing
To run standard unit tests locally:
```bash
make test
```

### 2. Concurrency and Race Auditing
To execute tests with Go's race detector active (enforced on all asynchronous writing paths):
```bash
go test -race ./...
```
*Note: Thread safety in all test utilities and mock objects (`MockSink`, `MockNotifier`) is enforced using standard Go `sync.Mutex` locks.*

### 3. Running High-Throughput Benchmarks
To simulate severe application logging volume:
```bash
go run cmd/test/main.go
```
This routine:
1.  Spins up two independent thread-safe mock listeners (for Logs and Notifications).
2.  Bootstraps a local `HighPerfLogger` profile targeting these sockets.
3.  Transmits exactly **1,000,000** log entries and calculates throughput metrics (logs/second).

### 4. Verification of Premium Features & Console Output
To verify audit blocking, smart sampling, and ecosystem handshakes:
```bash
go test -v ./tests -run TestPremium
```
To visually inspect structured 8-column text output:
```bash
go run cmd/see-console-output/example_text_output.go
```

---

## Continuous Integration Quality Gates

The `flexible-logger` CI pipeline (`.github/workflows/ci.yml`, delegated to `Bastien-Antigravity/fleet-operation-brain/.github/workflows/master-ci.yml@develop`) executes automated quality checks on every push and pull request:
1.  **Formatting & Manifest Hygiene**: Verifies `gofmt -l` cleanliness, exact Go toolchain version parity (`go 1.25.8`), absence of local `replace` directives, and `GOWORK=off go mod verify`.
2.  **Standalone Build & Mandatory Race Suite**: Compiles all packages and executes the full test suite with the Go race detector enabled (`GOWORK=off go build ./...` and `GOWORK=off go test -v -race ./...`).
3.  **Release Gate (`.github/workflows/release.yml`)**: Validates `VERSION.txt` tag parity and runs `GOWORK=off go test -v -race ./...` across the full repository prior to publishing artifacts.
