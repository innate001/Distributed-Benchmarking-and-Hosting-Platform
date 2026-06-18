# ADR 003: Dual PostgreSQL + Redis Storage Topology

## Status
Approved

## Context
A high-performance trading platform requires both long-term storage of run histories, historical metrics, and correctness validation files, alongside sub-millisecond leaderboard caching and rapid live stream telemetry buffering.

Using a single database for both workloads presents severe challenges:
1. Relational databases (e.g., standard PostgreSQL) struggle with high-velocity write throughput when storing raw, per-second tick telemetry logs (e.g., 20K+ raw metrics per second).
2. Monolithic database solutions cannot deliver sub-millisecond responses when multiple live WebSocket dashboards read and pull rank sorted lists.
3. Completely in-memory databases (e.g., raw Redis) risk massive data loss if a power drop occurs, which is unacceptable for tracking contestant submissions, history, and official standings.

## Decision
We implement a **Dual-Tier Storage Topology** dividing responsibilities between **PostgreSQL (with TimescaleDB extension)** and **Redis**.

### 1. PostgreSQL + TimescaleDB (Persistent Layer)
- **Submissions & Correctness Records:** Persisted in standard PostgreSQL tables (`submissions`) for ACID compliance, holding the single source of truth for official run outcomes, statuses, and final scores.
- **High-Velocity Telemetry Ticks:** Handled by the **TimescaleDB** extension. The `run_metrics` table is defined as a **TimescaleDB hypertable**, partitioning high-volume metric logs automatically by timestamp. This maintains linear write speeds and facilitates rapid historical range queries.

### 2. Redis Cache & Streams (Ephemeral / Real-time Layer)
- **Live Ingestion Pipeline:** High-velocity raw fills are pushed immediately into a Redis Stream `telemetry.raw`. This acts as an ultra-fast asynchronous queue buffer.
- **WebSocket Live Leaderboard:** Official rankings are cached inside a Redis **Sorted Set** (`leaderboard`). This delivers instantaneous O(log N) standings retrieval, allowing the WebSocket leaderboard server to push real-time delta frames immediately to hundreds of dashboard clients without hitting PostgreSQL.

## Consequences
- **Pros**:
  - **Scale Readiness:** TimescaleDB seamlessly handles high-rate ingestion without locking or table fragmentation.
  - **Sub-millisecond Visuals:** Leaderboard dashboard operations read directly from memory, achieving zero lag.
  - **Transactional Integrity:** Official submission records are strictly protected by standard relational ACID guarantees.
- **Cons**:
  - **Ops Overhead:** Running both Postgres and Redis clusters increases deployment and maintenance complexity (mitigated by provisioning them as managed AWS RDS and ElastiCache instances via Terraform).
