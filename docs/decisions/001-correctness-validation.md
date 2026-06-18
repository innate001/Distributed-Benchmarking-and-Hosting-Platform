# ADR 001: Correctness Validation via Pre-Computed Fills

## Status
Approved

## Context
Correctness is a critical component of the scoring formula (30%). In high-frequency trading and matching engines, even minor discrepancies in order crossing, execution price selection, quantity subtraction, FIFO time priority, or order cancellation can lead to severe trading errors, financial losses, or cheating. 

To benchmark contestant matching engines at scale (10K+ runs, high TPS), we need a validation mechanism that is:
1. **Deterministic**: Same input trace must always produce the same reference matching state and fill execution reports.
2. **Performant**: Comparing millions of events per second should not bottleneck the system.
3. **Robust to Float Precision Issues**: Standard IEEE-754 floats introduce rounding errors (e.g., `19.99 * 100` might become `1998.9999999999998`). This is unacceptable for trade matching and price matching.

## Decision
We implement a two-step deterministic pre-compute validation model:

### 1. Fixed-Point Representation
All prices in internal matching engine data structures, database tables, and the validation comparison logic are represented as fixed-point integers (`int64`). 
- **Scale factor**: `10,000` (4 decimal places, e.g., `$100.50` -> `1005000`).
- APIs and input profiles convert from external float strings to `int64` at boundaries and convert back when outputting to contestants.

### 2. Pre-Computed Truth Cache
Instead of running a reference engine in real-time alongside every single contestant pod (which would consume double the CPU/RAM and introduce race conditions/scheduling jitter), we pre-compute the matching results:
- A deterministic trace of 50,000 orders (including LIMIT, MARKET, and CANCEL requests) is generated under a fixed seed.
- This trace is executed once offline through our reference matching engine (`services/validator`).
- The resulting trade executions (fills) are stored in the PostgreSQL database in the `expected_fills` table.
- Each expected fill records:
  - `order_id` (the incoming order)
  - `match_order_id` (the resting order that was crossed)
  - `side` (BUY/SELL of the incoming order)
  - `price` (fixed-point `int64`)
  - `quantity` (matched volume)
  - Execution sequence order (implied by auto-increment/sequence index or deterministic sorting)

### 3. Verification Rules
During a contestant load test run:
1. The Load Generator bombards the contestant engine with the pre-generated trace.
2. The contestant engine processes the orders and returns its fill events via WebSocket/POST.
3. The Load Generator writes these raw contestant fills into a Redis Stream `telemetry.raw`.
4. The Correctness Comparison service reads these fills, sorts them by arrival/processing sequence per order, and compares them to the `expected_fills` stored in PostgreSQL.
5. **Exact Match Criteria**:
   - The contestant must generate the exact same set of fills (same `order_id`, same `match_order_id`, same matching execution `price`, and same `quantity`).
   - The order of fills for a single order must match the FIFO/LIFO priority of execution.
   - Minor timestamp variations due to network transit or VM scheduling are ignored (i.e. `timestamp_ns` is NOT compared for exact equality, but the logical sequence of matches MUST be identical).
6. **Scoring Calculation**:
   - `Correctness % = (correct_fills / total_expected_fills) * 100`
   - Any missing, extra, or incorrectly matched fills (wrong price, wrong counterparty order ID, wrong quantity) reduce the score.

## Consequences
- **Pros**:
  - Extremely fast and lightweight. Validation is just a database join/hash map lookup.
  - 100% reproducible. The expected output is fixed and immutable for a given trace.
  - Zero performance impact on the active load generator or contestant container during the benchmark run.
- **Cons**:
  - The contestant matching engine must match our exact Price-Time Priority and resting matching rules. (This is standard and documented in the contestant guide).
  - Trace profile updates require rebuilding the precompute table (fully automated via `scripts/precompute-trace.bat`).
