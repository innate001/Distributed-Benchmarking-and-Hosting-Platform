# Official Scoring Engine Specifications & Formulas

This document outlines the official metrics collection parameters and composite scoring equations utilized by the **QuantCraft Scoring Engine** to calculate submission rankings during the **IICPC Hackathon**.

---

## 📊 The Composite Scoring Formula

Each contestant's final rank is determined by a weighted composite score combining three critical factors: **Latency (40%)**, **Throughput (30%)**, and **Correctness (30%)**.

$$\text{Final Score} = 0.40 \times \text{Latency Score} + 0.30 \times \text{Throughput Score} + 0.30 \times \text{Correctness Score}$$

---

## 📐 Individual Dimension Metric Calculations

### 1. Latency Score (40% Weight)
* **Goal:** Maintain microsecond-level matching speeds under massive order volumes.
* **Metric Captured:** The 99th percentile ($p99$) execution latency measured in microseconds ($\mu s$).
* **Equation:**
  $$\text{Latency Score} = \max\left(0, 100 - 20 \times \log_{10}\left(\max\left(1, \frac{p99_{\mu s}}{1000}\right)\right)\right)$$
* **Design SLA Details:** 
  - An execution latency of **under 1 millisecond** earns a full score of **100**.
  - A tail latency of **10ms** scores an **80**.
  - A tail latency of **300ms** scores a **~50**, which makes this scoring model suitable and meaningful for local development setups.
  - Latencies exceeding **100 seconds** will result in a **0**.
  - Jitter-free, garbage-collected environments are essential to prevent tail latency spikes.

### 2. Throughput Score (30% Weight)
* **Goal:** Maximize transaction matching velocity.
* **Metric Captured:** Sustained Transactions Per Second ($TPS$) measured over the active load benchmarking phase.
* **Equation:**
  $$\text{Throughput Score} = \min\left(100, \frac{\text{Sustained TPS}}{50,000} \times 100\right)$$
* **Design SLA Details:**
  - A throughput exceeding **50,000 TPS** earns the maximum score of **100**.
  - Systems yielding 25,000 TPS earn a score of 50.
  - Multi-threaded asynchronous order ingestion and Lock-Free matching rings are highly recommended to maximize this score.

### 3. Correctness Score (30% Weight)
* **Goal:** Flawless transaction integrity. Even a single execution rounding error or out-of-order execution priority will reduce the correctness score.
* **Metric Captured:** Percentage of exact matching executions against our offline reference engine truth files.
* **Equation:**
  $$\text{Correctness Score} = \frac{\text{Correct Fills}}{\text{Total Expected Fills}} \times 100$$
* **Validation SLA Rules:**
  - **No float precision drift:** All prices are compared using `int64` fixed-point units (Price × 10000). Any float casting mismatch results in immediate score deduction.
  - **Order Priority:** Bids and asks must cross strictly following standard **Price-Time Priority (FIFO)** rest rules.
  - **Sequence Alignment:** Expected fills are ordered by execution sequence (FIFO priority). Actual fills are compared position-by-position against expected fills. Each fill position must match on `match_order_id` (the resting order that was crossed), executed fixed `price`, and executed volume `quantity`.
  - **Proportional Scoring:** The score is the proportion of correctly matched fills. A contestant with 90% positionally-correct fills receives 90/100.
  - **Sequential Delivery:** Orders are delivered to the contestant engine in deterministic trace order (Phase A: 1 bot, phase=correctness) to ensure fair comparison against the reference engine.

#### Two-Phase Load Pipeline

Correctness scoring uses metrics from **Phase A** only, while latency and throughput scoring use metrics from **Phase B** only:

- **Phase A — Correctness Validation:** Single sequential bot (`--bots 1 --phase correctness`). Fills are compared positionally against pre-computed expected fills. This phase produces the `correctness_score`.
- **Phase B — Stress Load Testing:** Concurrent bot fleet (`--bots 10 --phase stress`). Latency and throughput are measured under high-concurrency load. This phase produces the `p99_latency_us` and `throughput_tps` metrics used for latency and throughput scoring.

Both phases run sequentially within the same sandbox session. The aggregator writes metrics to the `run_metrics` table with a `phase` column to separate the two phases. The scoring engine queries `WHERE phase = 'stress'` for latency/throughput metrics and reads `correctness_score` from the `submissions` table (populated by the validator from Phase A telemetry).
