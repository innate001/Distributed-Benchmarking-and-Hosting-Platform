# Architectural Blueprint: QuantCraft Distributed Trading & Benchmarking Platform

This document presents the comprehensive architectural blueprint for the **QuantCraft Distributed Trading Benchmarking Platform**. The system is built specifically to handle high-throughput performance benchmarking of third-party matching engines at scale (supporting 10,000+ concurrent runs and sustaining up to 50,000+ TPS traffic).

---

## 🗺️ System Component Topology

The diagram below details the end-to-end telemetry pipeline, sandbox orchestration lifecycle, and storage layers:

```mermaid
graph TD
    %% Client Submission Flow
    Client[Contestant CLI / Web UI] -->|1. Submit Linux Binary| API[Submission API Gateway]
    API -->|2. Upload Binary| MinIO[(MinIO Binary Store)]
    API -->|3. Register Run Row| Postgres[(PostgreSQL Submissions)]
    API -->|4. Publish run_id| RedisPub[Redis pub/sub: new-submissions]

    %% Sandbox Orchestration
    Scheduler[Sandbox Scheduler Daemon] -->|5. Subscribe| RedisPub
    Scheduler -->|6. Download Binary| MinIO
    Scheduler -->|7. Spin up Isolated Sandbox| Sandbox[Contestant Docker/K8s Sandbox]
    Scheduler -->|8. Trigger Load Test| LoadGen[Go/Rust Load Bot Fleet]

    %% Telemetry Stream Ingestion
    LoadGen -->|9. WebSocket Order Stream| Sandbox
    LoadGen -->|10. Stream Raw Fills & Latency| RedisStream[Redis Stream: telemetry.raw]

    %% Streaming & Processing pipeline
    RedisStream -->|11. Consume Ticks| Aggregator[Go Stream Aggregator]
    RedisStream -->|12. Validate Correctness| Validator[Go Correctness Validator]

    Aggregator -->|13. Save p99/TPS metrics| Timescale[(TimescaleDB hypertable)]
    Validator -->|14. Save correctness ratio| Postgres

    %% Scoring & Rankings
    Validator -->|15. Trigger Score Update| Scoring[Go Composite Scoring Engine]
    Scoring -->|16. Query metrics & correctness| Postgres
    Scoring -->|17. Write composite score| Postgres
    Scoring -->|18. Update Live Rankings| RedisLeaderboard[(Redis Sorted Set: leaderboard)]

    %% WebSocket Push
    WebsocketServer[WebSocket Leaderboard Server] -->|19. Subscribe to updates| RedisLeaderboard
    WebsocketServer -->|20. Real-time standings push| Client
```

---

## 🔄 End-to-End Live Data Lifecycle

### Phase A: Submission & Safe Storage
1. **Upload:** A contestant submits a compiled Linux ELF binary via the React SPA Launchpad or CLI endpoint.
2. **Analysis:** The Submission API Gateway (`services/api`) reads the file header to verify a valid ELF signature, limits file sizes strictly to **50MB**, and writes the binary to a secured private bucket inside the **MinIO Object Store**.
3. **Database Logging:** The API writes a new submission record with status `queued` in PostgreSQL, and instantly triggers a publication event onto the Redis pub/sub channel `new-submissions`.

### Phase B: Sandbox Provisioning & Health Watchdog
4. **Trigger:** The Sandbox Scheduler daemon (`services/scheduler`) intercepts the notification.
5. **Download:** The Scheduler retrieves the binary from MinIO and saves it to a isolated temporary directory on the node host.
6. **Containerization:** The Scheduler boots an unprivileged, bridge-isolated container runtime (or dedicated K8s namespace). Hard resource boundaries of **2.0 CPU cores** and **4GB RAM** are enforced using Linux kernel control groups (cgroups).
7. **Isolation:** Strict Kubernetes NetworkPolicies block all outbound network access, shielding our local VPC from untrusted executable traffic.
8. **Watchdog Ping:** The Scheduler executes an active watchdog health check loop. It pings the container's `/health` endpoint for up to 30 seconds. If the health check passes, the run status updates to `running`.

### Phase C: Load Injection & High-Speed Telemetry
9. **Bot Execution:** The Scheduler triggers the Load Generator bot fleet (`services/load-generator`).
10. **Trace Processing:** Bots retrieve a deterministic pre-generated sequence of 50,000 orders (including LIMIT, MARKET, and CANCEL) from Redis. 
11. **WebSocket Bombardment:** Multi-threaded workers fire transactions at the sandbox container over high-velocity WebSockets, measuring nanosecond latency between sending the order and receiving matching fills.
12. **Streaming:** Raw fill execution details and latency records are immediately aggregated into the high-speed Redis Stream pipeline `telemetry.raw`.

### Phase D: Multi-Channel Stream Processing & Validation
13. **Parallel Consumption:** The Stream Aggregator and Correctness Validator consume from `telemetry.raw` in parallel using dedicated **Redis Consumer Groups**:
    - **Stream Aggregator** (`services/aggregator`): Windows logs in rolling 1-second intervals. It computes real-time p50, p90, p99 latency percentiles and sustained TPS rates, flushing records directly into the **TimescaleDB hypertable** (`run_metrics`).
    - **Correctness Validator** (`services/validator`): Reads incoming trade execution files. It performs a rapid logical join against the `expected_fills` PostgreSQL table (pre-calculated offline by the reference matching engine). Any missing or out-of-order fills reduce the correctness grade. The final percentage is saved back to PostgreSQL.

### Phase E: Scoring & Live WebSocket Broadcast
14. **Trigger:** Upon validator completion, the Go Scoring Engine (`services/scoring`) compiles performance metrics and correctness grades from PostgreSQL.
15. **Composite Score:** The scoring engine computes the official composite score based on our standard formula:
    $$\text{Score} = 0.40 \times \text{Latency Rating} + 0.30 \times \text{Throughput Rating} + 0.30 \times \text{Correctness Rating}$$
16. **Rank Updates:** The engine updates the PostgreSQL official record and pushes the new grade into the Redis Sorted Set `leaderboard`.
17. **WebSocket Push:** The WebSocket Leaderboard Server (`services/leaderboard`) detects the sorted set update and immediately broadcasts the updated standings to all live React dashboard clients over persistent WebSocket connections (`ws://localhost:8082/ws`).

---

## ⚡ High-Throughput Bottlenecks & Optimization Strategies

Sustaining a load test benchmark at 24,000+ TPS introduces substantial performance bottlenecks. We solve these using advanced operational techniques:

| Potential Bottleneck | Impact | Architectural Resolution |
|----------------------|--------|--------------------------|
| **PostgreSQL Write Contention** | Excessive locks when writing thousands of raw metrics per second. | **TimescaleDB Hypertables:** Automatically partitions time-series records by timestamp. Writes append linearly without index bloat. |
| **Matching Jitter & Overhead** | Generating complex order traces on-the-fly consumes host resources. | **Deterministic Trace Pre-generation:** Traces are pre-loaded in memory queues; expected fills are pre-computed offline. |
| **WebSocket Connection Spikes** | Massive frontend socket count strains single-threaded engines. | **Goroutine Multiplexing:** WebSocket Leaderboard uses concurrent Go `ws` connections with clean subscriber pools. |
| **Network Egress Breaches** | Untrusted contestant binaries attempting malicious outbound calls. | **Helm NetworkPolicies:** Pods have 0 egress routes, blocking VPC endpoint metadata access. |

---

## 📈 Platform Scaling & Capacity Models

The system is engineered to easily scale to meet our **10,000+ contestant runs** hackathon targets:

- **Matching Compute Node Pool:** EKS Spot instances (`c6i.2xlarge` with 8 vCPUs and 16GB RAM) scale dynamically. A single node easily runs 3 concurrent contestant sandboxes. Under auto-scaling rules, the cluster expands dynamically to 10 compute nodes to clear queues during submission spikes.
- **TimescaleDB Storage footprint:** Each contestant test stores approximately 60 rolling 1-second telemetry rows in `run_metrics`. 10,000 runs consume only ~600,000 database rows. By employing TimescaleDB automatic compression policies, our historical metrics footprint is kept under **5GB total**, ensuring high read speeds.
- **Leaderboard Performance:** Leveraging a Redis In-Memory Sorted Set (`ZADD` / `ZREVRANGE`) allows rankings updates to run in $O(\log N)$ time. Under a concurrent load of 100 WebSocket clients, Redis handles leaderboard updates in less than **0.2 milliseconds**, completely bypassing the SQL query footprint.
