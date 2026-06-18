-- Initialize IICPC Benchmarking Database

-- Ensure TimescaleDB extension is enabled
CREATE EXTENSION IF NOT EXISTS timescaledb CASCADE;

-- Submissions Table
CREATE TABLE IF NOT EXISTS submissions (
    id             UUID PRIMARY KEY,
    contestant_id  TEXT NOT NULL,
    status         TEXT NOT NULL DEFAULT 'queued', -- queued, building, running, finished, failed
    minio_key      TEXT,
    docker_image   TEXT,
    pod_name       TEXT,
    endpoint_url   TEXT,
    correctness_score DOUBLE PRECISION DEFAULT 0.0,
    latency_score     DOUBLE PRECISION DEFAULT 0.0,
    throughput_score  DOUBLE PRECISION DEFAULT 0.0,
    raw_sustained_tps DOUBLE PRECISION DEFAULT 0.0,
    final_score       DOUBLE PRECISION DEFAULT 0.0,
    error_msg         TEXT,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Index for contestant status tracking
CREATE INDEX IF NOT EXISTS idx_submissions_status ON submissions(status);
CREATE INDEX IF NOT EXISTS idx_submissions_contestant ON submissions(contestant_id);

-- Expected Fills Table (pre-computed by the Reference Matching Engine)
CREATE TABLE IF NOT EXISTS expected_fills (
    trace_id           TEXT NOT NULL,
    order_index        INT NOT NULL,
    order_id           TEXT NOT NULL,
    match_order_id     TEXT NOT NULL DEFAULT '',
    expected_price     BIGINT NOT NULL,    -- fixed-point: price * 10000
    expected_qty       INT NOT NULL,
    order_sequence_no  INT NOT NULL,       -- sequence_no of the incoming order that generated this fill
    PRIMARY KEY (trace_id, order_index)
);

-- Index for fast lookup by trace and order ID
CREATE INDEX IF NOT EXISTS idx_expected_fills_lookup ON expected_fills(trace_id, order_id);

-- Run Metrics Table (rolling telemetry aggregated per second)
CREATE TABLE IF NOT EXISTS run_metrics (
    time           TIMESTAMPTZ NOT NULL,
    run_id         UUID NOT NULL,
    phase          TEXT NOT NULL DEFAULT 'stress',
    p50_latency_us DOUBLE PRECISION NOT NULL,
    p90_latency_us DOUBLE PRECISION NOT NULL,
    p99_latency_us DOUBLE PRECISION NOT NULL,
    throughput_tps  INT NOT NULL,
    error_rate     DOUBLE PRECISION NOT NULL
);

-- Make it a TimescaleDB hypertable
SELECT create_hypertable('run_metrics', 'time', if_not_exists => TRUE);

-- Index for retrieving metrics for a specific run sorted by time
CREATE INDEX IF NOT EXISTS idx_run_metrics_run_time ON run_metrics(run_id, time DESC);
CREATE INDEX IF NOT EXISTS idx_run_metrics_phase ON run_metrics(run_id, phase);
