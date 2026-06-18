# ADR 005: Lightweight Redis Streams for Telemetry Pipeline

## Status
Approved

## Context
Our platform handles rapid streaming of trade executions, bot latencies, and transaction metrics (peak load sustaining 24,000+ TPS). We need a messaging queue/streaming pipeline to buffer these events before consumption by our Aggregator and Validator microservices.

A traditional approach for high-volume streaming is **Apache Kafka**. However, introducing Kafka for our hackathon platform presents severe trade-offs:
1. **Operational Complexity:** Kafka requires a ZooKeeper/KRaft cluster, separate schemas registry, complex consumer configuration, and massive JVM overhead.
2. **Infrastructure Resource Overhead:** Running a minimal resilient Kafka cluster requires significant CPU and memory footprints, consuming resources that could otherwise be allocated to running contestant sandbox runs.
3. **Latency Profiles:** We require ultra-low latency queue buffering. Kafka is designed for high-throughput batching, which adds queuing delays.

## Decision
We select **Redis Streams with Consumer Groups** to handle our telemetry and execution logs pipeline.

### 1. Ultra-Low Queuing Overhead
- Redis Streams is built directly into our existing Redis cache. Pushing events uses high-speed `XADD`, delivering sub-millisecond execution times and avoiding the need to deploy and manage a second cluster layer.

### 2. Stream Consumer Groups for Scaling
- We leverage Redis **Consumer Groups** (`XGROUP`) to partition telemetry flows.
- The **Stream Aggregator** and **Correctness Validator** microservices register as distinct consumers in their respective groups. This allows us to scale instances dynamically, automatically load-balancing telemetric events and tracking consumed offsets safely via `XACK`.

### 3. Queue Buffer Sizing
- Stream sizes are capped using the `MAXLEN ~ 100000` argument on `XADD`. This prevents memory leaks by retaining only the active run data while older ticks are flushed out, since long-term time-series persistence is handled in TimescaleDB.

## Consequences
- **Pros**:
  - **Zero Extra Infrastructure:** We reuse our high-speed Redis cluster, keeping operations extremely clean and simple.
  - **Astonishing Latency:** Buffering is performed entirely in memory, delivering near-zero queuing delays.
  - **Safe Scaling:** Consumer groups guarantee that metrics processing is distributed evenly among aggregator nodes.
- **Cons**:
  - Redis Streams lacks the massive multi-terabyte persistence guarantees of Kafka on disk. This is mitigated by archiving aggregated records into PostgreSQL/TimescaleDB immediately.
