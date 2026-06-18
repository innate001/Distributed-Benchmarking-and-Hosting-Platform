# QuantCraft Onboarding Roadmap & Architectural Blueprint

Welcome to the **IICPC Summer Hackathon 2026** team! This onboarding guide is designed to get you from a fresh clone of the codebase to your first production-ready commit. 

The QuantCraft platform is a high-performance **Distributed Benchmarking and Hosting Platform** built to securely host contestant matching engines and stress-test them with a simulated bot fleet, capturing microsecond-level telemetry and streaming live scoring metrics to a real-time leaderboard.

---

## 1. THE ARCHITECTURAL BLUEPRINT (THE BIG PICTURE)

### End-to-End System Topology

Below is the visual lifecycle of a submission: from ELF upload to real-time leaderboard broadcast.

```
       +---------------------------------------------+
       |         Contestant CLI / Web UI             |
       +-------------------+-----------------+-------+
                           | (1) Upload ELF  ^ (8) Live Standings
                           v (Binary File)   | (WebSocket Connection)
             +-------------+-------------+   |
             |  Submission API Gateway   |   |
             |     (services/api)        |   |
             +------+--------------+-----+   |
                    |              |         |
     (2) Save Blob  |              | (3) Insert Row
                    v              v         |
             +------+------+ +-----+-----+   |
             |    MinIO    | | PostgreSQL|   |
             | Object Store| | (Metadata)|   |
             +------+------+ +-----+-----+   |
                    ^              ^         |
    (5) Get Binary  |              | (14) Read/Write Scores
                    |              |         |
             +------+--------------+-----+   |   +--------------------+
             | Sandbox Scheduler Daemon  +---+---> Redis Cache        |
             |    (services/scheduler)   | (4)   | - Pub/Sub Channels |
             +------+--------------+-----+ Pub   | - telemetry.raw    |
                    |              |             | - leaderboard ZSet |
    (6) Spawn Pod   |              | (7) Trigger +----------+---------+
                    v              v                        ^
             +------+------+ +-----+-----+                  |
             | Contestant  | | Bot Fleet |                  | (13) Broadcast
             |  Sandbox    | | (LoadGen) |                  |
             | (Isolated)  | +-----+-----+                  |
             +------+------+       |                        |
                    ^              | (9) WS Trades          |
                    +--------------+                        |
                           |                                |
                           | (10) Record Fills & Latency    |
                           v                                |
                     +-----+----------------+               |
                     | Redis Stream         +-------+       |
                     | (telemetry.raw)      |       |       |
                     +--+----------------+--+       |       |
                        | (11) Consume   | (11)     |       |
                        |      Ticks     | Consume  |       |
                        v                v          v       v
             +----------+---------+  +---+-----+  +-+-------+--------+
             | Stream Aggregator  |  |Validator|  | WebSocket Server |
             | (serv/aggregator)  |  |(serv/val)|  | (serv/leaderbrd) |
             +----------+---------+  +---+-----+  +------------------+
                        |                |
         (12) Flush     |                | (12) Write Correctness
         Metrics        v                v
                  +-----+----------------+-----+
                  |   TimescaleDB Hypertables  |
                  |   - run_metrics            |
                  |   - expected_fills         |
                  +----------------------------+
```

### Architectural Decisions & Technology Rationale

The team selected this specific stack to solve core high-throughput and low-latency challenges:

#### A. Go (Golang) — The Core Engine
*   **Why**: Go compiled binaries produce zero runtime dependency overhead and offer static type-safety. Go's runtime executes lightweight threads (**Goroutines**) managed by a highly efficient scheduler.
*   **Application**: Every microservice in our repository is written in Go. This allows the `load-generator` and `aggregator` to handle concurrent tasks, network multiplexing, and rapid batch flushes with minimal CPU overhead.

#### B. Kubernetes (K8s) & Docker — The Isolation Layer
*   **Why**: Contestant binaries are untrusted third-party code. We must isolate their runs from host systems and other contestants.
*   **Application**: The scheduler wraps binaries inside bridge-isolated containers. In production K8s, strict `NetworkPolicies` isolate contestant namespaces, blocking all internet egress (preventing AWS metadata scraping or reverse shells) while cgroups cap resources to prevent Denial-of-Service (DoS) CPU/RAM starvation.

#### C. PostgreSQL + TimescaleDB — The Persistent Layer
*   **Why**: Standard relational DBs fragment and slow down under high-volume writes. TimescaleDB partitions table records dynamically by time chunks (**hypertables**), maintaining flat insertion times.
*   **Application**: Standard Postgres handles metadata records (`submissions`) needing ACID guarantees. The TimescaleDB extension stores raw metrics logs (`run_metrics`) at a rate of ~60 rows per run without index lockups.

#### D. Redis Cache, Pub/Sub & Streams — The Ephemeral Layer
*   **Why**: We need a sub-millisecond, memory-backed messaging engine.
*   **Application**: 
    1.  **Pub/Sub**: Triggers asynchronous scheduler tasks (`new-submissions` channel) and broadcasts live scores to the leaderboard server (`leaderboard-updates`).
    2.  **Sorted Sets (ZSet)**: Caches standing lists under the `leaderboard` key. It guarantees $O(\log N)$ updates (`ZADD`) and reads (`ZREVRANGEBYSCORE`), bypassing database loads.
    3.  **Redis Streams (`telemetry.raw`)**: Buffers tick logs before processing.

> [!NOTE]
> **Why Redis Streams instead of Apache Kafka?**
> A traditional approach for high-volume telemetry utilizes Apache Kafka. However, the team explicitly chose Redis Streams due to the following trade-offs (detailed in [ADR 005: Lightweight Redis Streams](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/docs/decisions/005-redis-streams-telemetry.md)):
> 1.  **Reduced Infrastructure Footprint**: Kafka requires ZooKeeper or KRaft nodes, schema registries, and a massive JVM memory footprint. We reuse our existing Redis cache instance, leaving more cluster resources to run contestant sandboxes.
> 2.  **Ultra-Low Queuing Delay**: Redis Streams operates in memory, delivering sub-millisecond write and read times, bypassing disk batching delays common in Kafka.
> 3.  **Consumer Groups**: Redis Streams supports Consumer Groups (`XGROUP`/`XREADGROUP`), allowing us to scale the Aggregator and Validator services horizontally and automatically load-balance messages with offsets verified via `XACK`.

---

## 2. REPOSITORY FILE TOPO-MAP (WHERE THE CODE LIVES)

The repository separates platform infrastructure from business microservices. Below is the mapping of components to directory nodes.

```
QuantCraft/
├── docs/                             # Architecture blueprints and design decisions
│   ├── decisions/                    # Approved ADRs (001 - 005)
│   ├── load-profiles/                # Static JSON traces (e.g., standard.json)
│   └── architecture.md
├── infra/                            # Infrastructure-As-Code and config templates
│   ├── docker-compose.yml            # Local dev services (MinIO, Redis, Postgres)
│   ├── helm/                         # Production Kubernetes Deployment manifests
│   │   └── quantcraft/               # Chart config, ingress, network isolation policies
│   ├── postgres-init.sql             # SQL Schema initialization script
│   └── terraform/                    # AWS resource provision definitions
├── scripts/                          # Utility commands for local environment setup
│   ├── setup.sh                      # Shell initialization script (Linux/Mac)
│   ├── setup.bat                     # Batch initialization script (Windows)
│   └── precompute-trace.bat          # Replays trace through ref engine to store in DB
├── services/                         # Go Microservices
│   ├── api/                          # Submission Gateway API (Port 8081)
│   │   ├── main.go                   # ENTRYPOINT: Multipart file upload and status check
│   │   └── go.mod
│   ├── scheduler/                    # Sandbox Scheduler Daemon
│   │   ├── main.go                   # ENTRYPOINT: Sub listener, docker spinner, watchdog
│   │   └── go.mod
│   ├── load-generator/               # Bot Fleet Load Generator
│   │   ├── main.go                   # ENTRYPOINT: Spawns bots, sends WS trades, logs stream
│   │   └── go.mod
│   ├── aggregator/                   # Stream Telemetry Aggregator
│   │   ├── main.go                   # ENTRYPOINT: Consumer group, p99 window buckets, Timescale flush
│   │   └── go.mod
│   ├── validator/                    # Correctness Validator Engine
│   │   ├── cmd/
│   │   │   ├── precompute/           # Pre-computation utility
│   │   │   │   └── main.go           # ENTRYPOINT: Populates expected_fills table offline
│   │   │   └── validator-service/    # Run Validator Service
│   │   │       └── main.go           # ENTRYPOINT: Matches contestant fills with expected fills
│   │   ├── orderbook.go              # Core L2 Price-Time Matching Orderbook logic
│   │   └── go.mod
│   ├── scoring/                      # Composite Scoring Engine
│   │   ├── main.go                   # ENTRYPOINT: Computes final metrics, writes to ZSet
│   │   └── go.mod
│   └── leaderboard/                  # WebSocket Leaderboard Server (Port 8082)
│       ├── main.go                   # ENTRYPOINT: Hub, WS clients, sub listener
│       └── go.mod
└── testing/                          # Test utilities and contestant mocks
    └── dummy-engines/
        └── echo-server/              # Mock engine mimicking a contestant submission
            └── main.go               # ENTRYPOINT: Echoes fills instantly for testing
```

---

## 3. GRANULAR CODE TRACING FOR A BEGINNER

Here is the exact step-by-step logic tracing a single transaction through the codebase.

```
 [load-generator] ---[WS Order Request]---> [echo-server (sandbox)]
        ^                                            |
        |                                     [WS Fill Response]
  (Latency Calc)                                     v
[publishTelemetry] <---(Chan)--- [reader loop] <-----+
        |
    (Pipeline)
        v
 [telemetry.raw] <---[XReadGroup]---> [aggregator] ---> [TimescaleDB]
```

### Step 1: The Bot sends an Order request
In [services/load-generator/main.go](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/services/load-generator/main.go#L360-L421), bot instances pop structured order definitions from a local shared channel and write them to the WebSocket socket.

```go
// 1. Record the system time before writing to the network
sendTime := time.Now()
var keySuffix string
if order.Type == "CANCEL" {
    keySuffix = "_cancel"
} else {
    keySuffix = "_active"
}

// 2. Store the order state and send time in a thread-safe map using OrderID as the key
sentTimes.Store(order.OrderID+keySuffix, order)
sentTimes.Store(order.OrderID+keySuffix+"_time", sendTime)
activeSends.Add(1)

// 3. Serialize order metadata to JSON bytes
orderBytes, err := json.Marshal(order)

// 4. Send the message over WebSocket text protocol
err = conn.WriteMessage(websocket.TextMessage, orderBytes)
```

### Step 2: The Sandbox receives the Order, processes it, and returns a Fill
For our trace, we look at the contestant simulation [testing/dummy-engines/echo-server/main.go](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/testing/dummy-engines/echo-server/main.go#L110-L158) acting as a sandbox running on port `8080`.

```go
// 1. Read message from the WebSocket connection
messageType, payload, err := conn.ReadMessage()

// 2. Parse the client order request
var req OrderRequest
err := json.Unmarshal(payload, &req)

// 3. Match Order (Dummy engine simulates an instant fill by matching the order against itself)
status := "FILLED"
fillPrice := req.Price
fillQty := req.Quantity

// 4. Build response containing execution details and nanosecond timestamp
resp := OrderResponse{
    OrderID:      req.OrderID,
    MatchOrderID: req.OrderID,
    Status:       status,
    FillPrice:    fillPrice,
    FillQty:      fillQty,
    TimestampNs:  time.Now().UnixNano(),
}

// 5. Serialize response and return back to the load generator client
respBytes, err := json.Marshal(resp)
err := conn.WriteMessage(websocket.TextMessage, respBytes)
```

### Step 3: The Bot reads the response and measures network round-trip latency
Back in [services/load-generator/main.go](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/services/load-generator/main.go#L302-L357), the reader loop thread continuously pulls bytes from the socket.

```go
// 1. Blocks until a message is received from the sandbox
_, msgBytes, err := conn.ReadMessage()

// 2. Immediately mark the receive time
recvTime := time.Now()

var resp OrderResponse
_ = json.Unmarshal(msgBytes, &resp)

// 3. Pull the matched order from our thread-safe tracking map
if val, ok := sentTimes.LoadAndDelete(resp.OrderID + keySuffix); ok {
    sentOrder := val.(Order)
    sendTime, _ := sentTimes.Load(resp.OrderID + keySuffix + "_time")
    sentTimes.Delete(resp.OrderID + keySuffix + "_time")
    
    // 4. Compute duration between write and read response
    var duration time.Duration
    if sendTime != nil {
        duration = recvTime.Sub(sendTime.(time.Time))
    }

    // 5. Pass telemetry object down a local Go channel buffer for background database aggregation
    telemetryChan <- TelemetryEvent{
        OrderID:      resp.OrderID,
        MatchOrderID: resp.MatchOrderID,
        Phase:        phase,
        Type:         sentOrder.Type,
        Side:         sentOrder.Side,
        Status:       resp.Status,
        Price:        resp.FillPrice,
        Qty:          resp.FillQty,
        Latency:      duration,
        Timestamp:    recvTime,
    }
    activeSends.Done()
}
```

### Step 4: Telemetry Events are flushed to Redis Stream in bulk
To avoid bottlenecking workers on database operations, a publisher thread in [services/load-generator/main.go](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/services/load-generator/main.go#L464-L528) batches telemetry writes.

```go
// 1. Initialize a pipeline to package multiple command writes in a single request RTT
pipe := rdb.Pipeline()
for _, event := range batch {
    // 2. Map fields to stream values, casting types to raw strings
    values := map[string]interface{}{
        "run_id":         runID,
        "order_id":       event.OrderID,
        "match_order_id": event.MatchOrderID,
        "phase":          event.Phase,
        "type":           event.Type,
        "status":         event.Status,
        "price":          strconv.FormatFloat(event.Price, 'f', 4, 64),
        "quantity":       strconv.Itoa(event.Qty),
        "latency_ns":     strconv.FormatInt(event.Latency.Nanoseconds(), 10),
        "timestamp_ns":   strconv.FormatInt(event.Timestamp.UnixNano(), 10),
    }

    // 3. Append command write into local pipeline slice
    pipe.XAdd(ctx, &redis.XAddArgs{
        Stream: "telemetry.raw",
        Values: values,
    })
}

// 4. Fire bulk commands to Redis Server
_, err := pipe.Exec(ctx)
```

### Step 5: The Stream Aggregator calculates p99 latency in a rolling second window
The service [services/aggregator/main.go](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/services/aggregator/main.go#L122-L196) runs a consumer loop parsing new entries from the stream.

```go
// 1. Fetch entries using Redis Consumer Group coordinates
streams, err := rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
    Group:    "aggregator-group",
    Consumer: "aggregator-worker-1",
    Streams:  []string{"telemetry.raw", ">"}, // '>' fetches messages never delivered to others
    Count:    100,
    Block:    2 * time.Second,
})

for _, stream := range streams {
    for _, xMsg := range stream.Messages {
        msg := parseXMessage(xMsg.Values)
        
        // 2. Bucket latency into integer second map coordinates
        eventSec := msg.TimestampNs / 1e9
        windowKey := msg.RunID + "/" + msg.Phase
        
        winMu.Lock()
        // Initialize map slice if missing
        if _, ok := windows[windowKey][eventSec]; !ok {
            windows[windowKey][eventSec] = &WindowStats{Latencies: make([]float64, 0)}
        }
        
        // 3. Store latency in microsecond format
        stats := windows[windowKey][eventSec]
        stats.Total++
        stats.Latencies = append(stats.Latencies, float64(msg.LatencyNs)/1000.0)
        winMu.Unlock()

        // 4. Send acknowledgment back to Redis
        rdb.XAck(ctx, "telemetry.raw", "aggregator-group", xMsg.ID)
    }
}
```

Every 2 seconds, the completed buckets are flushed to TimescaleDB (see [services/aggregator/main.go](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/services/aggregator/main.go#L236-L315)):

```go
// 5. Calculate p99 percentile (after sorting microseconds slice ascending)
sort.Float64s(stats.Latencies)
n := len(stats.Latencies)
p99 := stats.Latencies[int(float64(n)*0.99)]
tps := stats.Total

// 6. Write rolling window metrics into TimescaleDB hypertable
_, err := db.ExecContext(ctx, `
    INSERT INTO run_metrics (time, run_id, phase, p50_latency_us, p90_latency_us, p99_latency_us, throughput_tps, error_rate)
    VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
`, windowTime, runID, phase, p50, p90, p99, tps, errRate)
```

### Step 6: Scoring Engine writes ranking score to Leaderboard ZSet
Upon run completion, [services/scoring/main.go](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/services/scoring/main.go#L92-L170) fetches metrics aggregates, computes the composite formula, and updates the leaderboard.

```go
// 1. Fetch metrics computed across the stress run phase
err = db.QueryRowContext(ctx, `
    SELECT COALESCE(AVG(p99_latency_us), 0.0), COALESCE(AVG(throughput_tps), 0.0), COUNT(*) > 0
    FROM run_metrics WHERE run_id = $1 AND phase = 'stress'
`, *runIDStr).Scan(&avgP99, &avgTPS, &hasMetrics)

// 2. Compute standardized component scores
latencyScore := 100.0 * (1.0 - avgP99/10000.0) // baseline 10ms
throughputScore := (avgTPS / 50000.0) * 100.0  // baseline 50k TPS

// 3. Generate weighted composite rank score
finalScore := 0.40*latencyScore + 0.30*throughputScore + 0.30*correctnessScore

// 4. Update Redis Leaderboard Sorted Set
err = rdb.ZAdd(ctx, "leaderboard", redis.Z{
    Score:  finalScore,
    Member: contestantID,
}).Err()

// 5. Publish standings notification payload onto pub/sub updates
rdb.Publish(ctx, "leaderboard-updates", jsonBytes)
```

---

## 4. SEQUENTIAL LEARNING ROADMAP & FIRST ASSIGNMENT

To master the codebase over the next few days, follow this curriculum:

```
+-----------------------------------+
| Day 1: Build & run local pipeline |
+-----------------+-----------------+
                  |
                  v
+-----------------------------------+
| Day 2: Test matching rules & trace|
+-----------------+-----------------+
                  |
                  v
+-----------------------------------+
| Day 3: Verify K8s resources & IaC |
+-----------------------------------+
```

*   **Day 1: Setup & Local Ingestion loop**
    *   Build and start the system locally with Docker. Run `scripts/setup.sh` or `scripts/setup.bat`.
    *   Compile the mock engine under `testing/dummy-engines/echo-server` using `go build`.
    *   Submit a mock run using a `curl` multipart POST request to the Submission Gateway API (`localhost:8081`). Watch logs print across services as it completes validation.
*   **Day 2: Trace Replay and Matching Engines**
    *   Inspect `services/validator/orderbook.go` to understand L2 limit orderbook logic and price-time priority crossing rules.
    *   Understand how trace profiles under `docs/load-profiles/` define simulated trading behaviors.
*   **Day 3: Infrastructure and Scaling Configuration**
    *   Inspect `infra/helm/quantcraft` configurations. Understand how PostgreSQL databases and MinIO object stores are mapped using statefulsets.

---

### First Code Assignment (Choose One)

Below are two high-value tasks ready for your first pull request.

#### Option A: Harden Sandbox Containment with Docker Resource Boundaries
*   **File to Modify**: [services/scheduler/main.go](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/services/scheduler/main.go) (around lines 200-208)
*   **Problem**: In local testing, the Sandbox Scheduler spawns contestant containers via `docker run` without resource limits. A bug or infinite loop in a contestant binary can consume 100% of the host machine's resources, starving other components.
*   **Expected Behavior**: The local docker run command must enforce strict cgroups boundaries as specified in **ADR 004** (max 2 CPUs, 4GB RAM, and disable memory swap).
*   **Implementation Plan**:
    1.  Locate the command constructor inside the scheduler's `runSubmissionSandbox` function.
    2.  Update the arguments slice to inject container constraints:
        *   `--cpus="2.0"` limits execution scheduling to 2 CPU cores.
        *   `-m="4g"` or `--memory="4g"` caps memory bounds at 4GB RAM (triggering container OOM-kills on overshoot).
        *   `--memory-swap="4g"` matches memory bounds, preventing swap leakage onto host disks.
    3.  Your updated command will look like this:
        ```go
        dockerRunCmd := exec.Command("docker", "run", "-d",
            "--name", containerName,
            "--network", "infra_default",
            "--cpus", "2.0",
            "--memory", "4g",
            "--memory-swap", "4g",
            "-p", "8080",
            "-v", volumeMount,
            "-w", "/app",
            "ubuntu:22.04",
            "sh", "-c", "chmod +x /app/binary && /app/binary --port 8080",
        )
        ```
    4.  Verify by running a CPU-spinning binary (e.g., `for { }` thread loop) and asserting using `docker stats` that CPU consumption stays bounded below 200%.

#### Option B: Hydrate Leaderboard Initial Standings from Redis ZSet
*   **File to Modify**: [services/leaderboard/main.go](file:///Users/abhijeet/Downloads/thesis%202/IICPC/QuantCraft/services/leaderboard/main.go) (around line 198-210, inside `fetchLeaderboard`)
*   **Problem**: When a new dashboard client connects, the WebSocket server triggers a slow SQL window function query against PostgreSQL to rank contestants. This violates our design goals (see **ADR 003**), which state the live leaderboard should be hydrated from the Redis Sorted Set `leaderboard` in $O(\log N)$ time.
*   **Expected Behavior**: Retrieve the top ranks dynamically from the Redis `leaderboard` Sorted Set and construct the hydration payload, fallback querying PostgreSQL only if Redis is empty.
*   **Implementation Plan**:
    1.  Inject the Redis Client interface dependency into `fetchLeaderboard` or access it from the main scope.
    2.  Query the Sorted Set in descending order to fetch the highest scores first:
        ```go
        // Fetch values and scores from Redis Sorted Set
        zRange, err := rdb.ZRevRangeWithScores(ctx, "leaderboard", 0, -1).Result()
        ```
    3.  Map the resulting elements (members represent `contestant_id`, scores represent `final_score`) into your `Submission` list array.
    4.  If the Redis Sorted Set returns empty (cold start), fallback to the current Postgres query and populate the Redis cache on the fly to hydrate next callers.
