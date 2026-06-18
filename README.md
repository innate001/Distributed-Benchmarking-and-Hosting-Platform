# QuantCraft: Distributed Trading & Benchmarking Platform

QuantCraft is a high-performance, decoupled, and secure distributed benchmarking platform designed to host and stress-test contestant-submitted trading infrastructure (such as matching engines and orderbooks). 

The platform secure-hosts contestant binaries, triggers a distributed fleet of trading bot workloads to simulate peak market volatility, captures real-time transaction telemetry at microsecond precision, and streams live composite scoring to a dynamic web dashboard.

---

## 🗺️ System Architecture

QuantCraft utilizes a decoupled microservices architecture with a dual-tiered data engine to sustain up to **50,000+ Transactions Per Second (TPS)**.

```
                   +-----------------------------------+
                   |      Contestant CLI / Web UI      |
                   +-----------------+-----------------+
                                     |
                                (1) Upload ELF
                                     v
                       +-------------+-------------+
                       |   Submission API Gateway  |
                       |       (services/api)      |
                       +------+--------------+-----+
                              |              |
               (2) Save Blob  |              | (3) Register Run
                              v              v
                       +------+------+ +-----+-----+
                       |    MinIO    | | PostgreSQL|
                       | Object Store| | (Metadata)|
                       +------+------+ +-----+-----+
                              ^              ^
              (5) Get Binary  |              | (14) Read/Write Scores
                              |              |
                       +------+--------------+-----+   +--------------------+
                       | Sandbox Scheduler Daemon  +---> Redis Cache        |
                       |    (services/scheduler)   |   | - Pub/Sub Channels |
                       +------+--------------+-----+   | - telemetry.raw    |
                              |              |         | - leaderboard ZSet |
              (6) Spawn Pod   |              | (7) Load+----------+---------+
                              v              v                    ^
                       +------+------+ +-----+-----+              |
                       | Contestant  | | Bot Fleet |              | (13) Broadcast
                       |  Sandbox    | | (LoadGen) |              |
                       | (Isolated)  | +-----+-----+              |
                       +------+------+       |                    |
                              ^              | (9) WS Trades      |
                              +--------------+                    |
                                     |                            |
                                     | (10) Record telemetry      |
                                     v                            |
                               +-----+----------------+           |
                               | Redis Stream         +---+       |
                               | (telemetry.raw)      |   |       |
                               +--+----------------+--+   |       |
                                  | (11) Consume   | (11) |       |
                                  v                v      v       v
                       +----------+---------+  +---+---+-++-------+--------+
                       | Stream Aggregator  |  |Validator|| WebSocket Server |
                       | (serv/aggregator)  |  |(serv/val)|| (serv/leaderbrd) |
                       +----------+---------+  +---+---+-++----------------+
                                  |                |
                   (12) Flush     |                | (12) Write Correctness
                   Metrics        v                v
                            +-----+----------------+-----+
                            |   TimescaleDB Hypertables  |
                            |   - run_metrics            |
                            |   - expected_fills         |
                            +----------------------------+
```

### Decoupled Pipeline Lifecycle:
1. **Code Submission:** Contestants submit a compiled Linux ELF binary via the UI/CLI. The Submission API Gateway validates the header signature and saves the binary block into **MinIO** storage.
2. **Sandbox Provisioning:** The Sandbox Scheduler Daemon receives a submission trigger over Redis Pub/Sub, pulls the binary, and boots an isolated Docker container/K8s pod. Strict cgroups limits (**2.0 CPUs, 4GB RAM**) and K8s `NetworkPolicies` (blocking internet egress) are applied.
3. **Stress Workloads:** The Scheduler triggers the multi-threaded **Load Generator (Bot Fleet)** to bombard the sandbox with a pre-generated sequence of 50,000 orders (LIMIT, MARKET, CANCEL) over high-velocity WebSockets.
4. **Telemetry Ingestion:** Real-time trade responses and round-trip latencies are captured by the bots and buffered in memory in the **Redis Stream** pipeline (`telemetry.raw`).
5. **Parallel Aggregation & Validation:**
   * **Stream Aggregator** computes rolling 1-second p50, p90, and p99 latency percentiles and TPS throughput, writing results to a **TimescaleDB hypertable**.
   * **Correctness Validator** reads trades from the stream and verifies matching outputs against pre-computed reference fills stored in PostgreSQL.
6. **Leaderboard Broadcast:** The Scoring Engine evaluates final scores (40% Latency, 30% Throughput, 30% Correctness) and updates the **Redis Sorted Set** (`leaderboard`). Standings updates are pushed to clients in real-time over the **WebSocket Leaderboard Server**.

---

## ⚡ Tech Stack Rationale

*   **Go (Golang):** Powering all microservices. The language was selected for its minimal runtime footprint, static compilation, and high concurrency model (Goroutines) which allows the load generator and aggregator to maximize resource usage.
*   **Redis (Cache, Streams, Pub/Sub):** Used as an ultra-low latency data plane. Telemetry data is buffered via **Redis Streams** instead of Kafka because it operates in memory with sub-millisecond execution times and runs without JVM resource overhead (see [ADR 005](docs/decisions/005-redis-streams-telemetry.md)). Real-time leaderboard listings are cached using Redis **Sorted Sets** (`ZSET`) to deliver O(log N) standings retrievals.
*   **PostgreSQL + TimescaleDB:** Serves as the persistent layer. Time-series metrics from tests are partitioned dynamically by time segments using **TimescaleDB Hypertables** to avoid typical disk lockups and write contention under load.
*   **Kubernetes & Docker:** Enforces containment. In production, contestant instances are isolated in separate namespaces with zero network egress routes, protecting VPC credentials and database nodes from third-party binary scripts.

---

## 📁 Repository Structure

```
QuantCraft/
├── docs/                             # Architectural guidelines and records
│   ├── decisions/                    # Approved ADRs (001 - 005)
│   ├── load-profiles/                # Static JSON trace records
│   └── architecture.md               # Visual system documentation
├── infra/                            # Infrastructure and deployment templates
│   ├── docker-compose.yml            # Local dev stack configuration
│   ├── helm/                         # Multi-namespace Helm Kubernetes chart
│   ├── postgres-init.sql             # SQL Schema migration definition
│   └── terraform/                    # AWS cloud infrastructure provisions
├── scripts/                          # Dev utilities and environment setup scripts
├── services/                         # Go Microservices
│   ├── api/                          # Submission Gateway API (Port 8081)
│   ├── scheduler/                    # Sandbox Scheduler Daemon
│   ├── load-generator/               # Distributed Bot Fleet Load Generator
│   ├── aggregator/                   # Stream Telemetry Aggregator
│   ├── validator/                    # Correctness Validator Engine
│   ├── scoring/                      # Composite Scoring Engine
│   └── leaderboard/                  # WebSocket Leaderboard Server (Port 8082)
└── testing/                          # Harness scripts and dummy targets
```

---

## 🚀 Getting Started (Local Development)

### Prerequisites
Make sure you have the following installed on your machine:
*   [Go 1.21+](https://go.dev/dl/)
*   [Docker & Docker Compose](https://www.docker.com/products/docker-desktop/)

### 1. Boot the Local Stack
Start the core storage layers (PostgreSQL + TimescaleDB, Redis, MinIO) by running the setup script in the workspace root:

**On macOS/Linux:**
```bash
./scripts/setup.sh
```

**On Windows:**
```cmd
.\scripts\setup.bat
```

This script will run `docker-compose`, wait for databases to become responsive, initialize table schemas, and register the storage bucket `submissions` inside MinIO.

### 2. Run the Platform Microservices
You can launch the individual Go services by navigating to their folder and executing `go run .`:

```bash
# Start the Submission Gateway
cd services/api && go run .

# Start the Sandbox Scheduler
cd services/scheduler && go run . --workspace=/absolute/path/to/QuantCraft

# Start the Stream Telemetry Aggregator
cd services/aggregator && go run .

# Start the WebSocket Leaderboard Server
cd services/leaderboard && go run .
```

---

## 🧪 Testing with a Dummy Binary

We have included a mock matching engine under `testing/dummy-engines/echo-server` that echoes back execution reports to test the pipeline.

### 1. Compile the Dummy Binary
Compile the binary for Linux ELF (since the sandbox scheduler runs it inside a Linux container):

```bash
cd testing/dummy-engines/echo-server
GOOS=linux GOARCH=amd64 go build -o my-echo-engine .
```

### 2. Upload the Binary
Submit the binary via `curl` to the Submission API Gateway:

```bash
curl -X POST http://localhost:8081/api/submissions \
  -F "contestant_id=alpha_trader" \
  -F "file=@./my-echo-engine"
```

The server will return a unique `run_id`:
```json
{"run_id":"8a93bc2f-dbca-49d7-814d-17e997a3cf91"}
```

### 3. Monitor the Benchmarking Run
You can poll the gateway for the submission test status:
```bash
curl http://localhost:8081/api/submissions/8a93bc2f-dbca-49d7-814d-17e997a3cf91/status
```

As the scheduler daemon executes the sandbox, the run will progress through:
`queued` $\rightarrow$ `deploying` $\rightarrow$ `running` $\rightarrow$ `validating` $\rightarrow$ `validating_complete` $\rightarrow$ `finished`.

Once completed, the JSON response will include your latency, throughput, correctness, and composite score:
```json
{
  "run_id": "8a93bc2f-dbca-49d7-814d-17e997a3cf91",
  "contestant_id": "alpha_trader",
  "status": "finished",
  "correctness_score": 100,
  "latency_score": 98.45,
  "throughput_score": 15.6,
  "final_score": 74.01,
  "created_at": "2026-06-18T22:54:00Z",
  "updated_at": "2026-06-18T22:56:00Z"
}
```

---

## 🏛️ Architectural Decision Records (ADRs)
For in-depth discussions on system design choices, read our published ADRs:
*   [ADR 001: Correctness Validation via Pre-Computed Fills](docs/decisions/001-correctness-validation.md)
*   [ADR 002: Deterministic Pre-Generated Order Traces](docs/decisions/002-trace-pregeneration.md)
*   [ADR 003: Dual PostgreSQL + Redis Storage Topology](docs/decisions/003-dual-db-storage.md)
*   [ADR 004: Secured Sandbox Isolation for Untrusted Executables](docs/decisions/004-sandbox-isolation.md)
*   [ADR 005: Lightweight Redis Streams for Telemetry Pipeline](docs/decisions/005-redis-streams-telemetry.md)
