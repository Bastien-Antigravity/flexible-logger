---
microservice: flexible-logger
type: note
status: active
tags:
- '#service/flexible-logger'
- '#domain/observability'
- '#zone/3-fleet'
- '#type/note'
- '#state/active'
---

# 🧬 Project DNA: flexible-logger

## Metadata
- Version: 0.0.1
- Classification: Tier-2 Pure-Go Foundation Library

## 🎯 High-Level Intent (BDD)
- **Goal**: High-throughput, lock-free, sink-based Go logging engine owning the canonical 12-level severity taxonomy, pooled `LogEntry` lifecycle, wire serializers (Text, JSONL, SSoT Cap'n Proto), independent notifiers, and `AppConfig`-bound declarative profiles.
- **Key Pattern**: **Strategy Pattern / Fan-Out / Lock-Free Atomic State Machine / Object Pooling (`sync.Pool`)**.

## 🛠 Technical Constraints
- **Language**: Go `1.25.8` (pure library, zero `cmd/` binaries, zero containerization).
- **Separation of Concerns**: Delegates base-dir discovery, connection management, `AppConfig`, and canonical Cap'n Proto schemas to `microservice-toolbox`; leaves key-value `Metadata` maps and CGO FFI bindings to `universal-logger`.
- **Architecture Standard**: Adheres to [[03-Tech-Stack/02-Project-Architecture/11-Microservice-Integration-Standard|Microservice Integration Standard]] and [[03-Tech-Stack/02-Project-Architecture/ADRs/ADR-007-Flexible-Logger-Lock-Free-Hot-Paths-AppConfig-mTLS-And-Foundation-SoC|ADR-007]].

## 👥 Roles & Responsibilities
- **Architect**:
    - Preserve lock-free async hot paths, `1 alloc/op` text serialization, `AppConfig` mTLS / `LiveConfig` endpoint failover, and pure dynamism (`FLEXIBLE_LOGGER_ENV_OR_FALLBACK_LEAK`).
- **Developer**:
    - Reference [[03-Tech-Stack/02-Project-Architecture/05-Microservice-Map|Microservice Map]], [[ARCHITECTURE.md]], and [[TESTING.md]] for observability topology and centralized `log-server` protocol compliance.
