# ADR 002: Deterministic Pre-Generated Order Traces

## Status
Approved

## Context
High-performance trading and matching engine validation requires firing substantial volumes of transaction traffic (e.g., 50,000+ orders comprising LIMIT, MARKET, and CANCEL actions) to accurately assess contestant latency metrics and maximum throughput capabilities. 

If the benchmarking bots generated order profiles dynamically (on-the-fly) during a live runner container session:
1. The CPU/RAM footprint of the generating algorithm inside the bot container would compete directly for resources against the contestant container on the host node, inducing measurement jitter.
2. Minor timing discrepancies or random seeds could yield divergent sequences, making exact, side-by-side performance comparison between runs of different contestants mathematically flawed.
3. Reference correct outcomes could not be pre-calculated and stored. The platform would be forced to run a reference matching engine concurrently alongside every execution run, doubling cluster resource consumption and cost.

## Decision
We decide to **pre-generate deterministic order traces offline** and buffer them in Redis lists prior to executing contestant benchmarks.

### 1. Static Ingestion Pipeline
- A dedicated trace generator utility (`services/trace-generator`) generates high-volume, structured transaction series using a cryptographically deterministic seed.
- These traces are stored as structured JSON arrays inside Redis lists (e.g., `trace:standard`).
- The load generator bot fleet simply pops orders sequentially from the pre-loaded Redis queue and fires them immediately over WebSockets. This eliminates all generation-related latency from the benchmark execution metrics.

### 2. Pre-computed Truth Tables
- Because the order trace is fixed and unchangeable, we process the entire trace through our reference matching engine offline, generating the exact expected trade fills (price, volume, crossing sequence).
- These expected outcomes are persisted into the `expected_fills` PostgreSQL table under a corresponding `trace_id` (e.g., `standard`).
- During active contestant evaluation, the validator only performs a fast SQL join or memory hashmap comparison between contestant fills and the `expected_fills` records, bypassing real-time reference calculation entirely.

## Consequences
- **Pros**:
  - **Zero Generation Overhead:** Firing pre-buffered arrays is extremely fast, allowing our bot fleet to achieve speeds sustaining **24,000+ TPS** locally.
  - **100% Reproducibility:** Every contestant is subjected to the exact same order matching flow, enabling perfect, un-skewed comparisons.
  - **Massive Resource Savings:** No active reference engine runs during the load-test execution phase.
- **Cons**:
  - Contestants could theoretically cheat if they memorize the static order trace (mitigated by generating multiple distinct trace sets and dynamically assigning a random trace ID on sandbox launch).
