package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"log/slog"
	"math"
	"os"
	"time"

	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
)

// ScoreResult represents the computed metrics and scores to be written to DB/Redis.
type ScoreResult struct {
	RunID            string    `json:"run_id"`
	ContestantID     string    `json:"contestant_id"`
	P99LatencyUs     float64   `json:"p99_latency_us"`
	SustainedTPS     float64   `json:"sustained_tps"`
	CorrectnessScore float64   `json:"correctness_score"`
	LatencyScore     float64   `json:"latency_score"`
	ThroughputScore  float64   `json:"throughput_score"`
	FinalScore       float64   `json:"final_score"`
	Timestamp        time.Time `json:"timestamp"`
}

func main() {
	runIDStr := flag.String("run-id", "", "The UUID of the submission run to score")
	redisAddr := flag.String("redis", "localhost:6379", "Redis address")
	dbConn := flag.String("db", "postgres://iicpc:iicpc_secret@iicpc-postgres:5432/iicpc?sslmode=disable", "PostgreSQL database DSN")
	flag.Parse()

	// Initialize structured logger
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if *runIDStr == "" {
		logger.Error("Missing required parameter: --run-id")
		os.Exit(1)
	}

	logger.Info("Starting scoring engine run", "run_id", *runIDStr)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Connect to Redis
	rdb := redis.NewClient(&redis.Options{
		Addr: *redisAddr,
	})
	if err := rdb.Ping(ctx).Err(); err != nil {
		logger.Error("Failed to connect to Redis", "error", err)
		os.Exit(1)
	}

	// Connect to PostgreSQL
	db, err := sql.Open("postgres", *dbConn)
	if err != nil {
		logger.Error("Failed to open DB connection", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		logger.Error("Failed to ping DB", "error", err)
		os.Exit(1)
	}

	// 1. Retrieve contestant information from submissions table
	var contestantID string
	var correctnessScore float64
	err = db.QueryRowContext(ctx, `
		SELECT contestant_id, correctness_score
		FROM submissions
		WHERE id = $1
	`, *runIDStr).Scan(&contestantID, &correctnessScore)

	if err != nil {
		if err == sql.ErrNoRows {
			// Submissions might be created on-the-fly for offline runs. Defaulting if missing
			logger.Warn("Run not found in submissions table. Using default contestant details for offline benchmark", "run_id", *runIDStr)
			contestantID = "offline_contestant"
			correctnessScore = 100.0 // Default to 100% correct for testing
		} else {
			logger.Error("Failed to query submissions table", "error", err)
			os.Exit(1)
		}
	}

	// 2. Query average p99 latency and sustained TPS from TimescaleDB hypertable
	// Only use metrics from the stress phase (multi-bot concurrent load)
	// to ensure latency/throughput scores reflect real-world concurrency performance.
	var avgP99 float64
	var avgTPS float64
	var hasMetrics bool

	err = db.QueryRowContext(ctx, `
		SELECT COALESCE(AVG(p99_latency_us), 0.0), COALESCE(AVG(throughput_tps), 0.0), COUNT(*) > 0
		FROM run_metrics
		WHERE run_id = $1 AND phase = 'stress'
	`, *runIDStr).Scan(&avgP99, &avgTPS, &hasMetrics)

	if err != nil {
		logger.Error("Failed to query run metrics", "error", err)
		os.Exit(1)
	}

	if !hasMetrics {
		logger.Warn("No rolling telemetry windows found in TimescaleDB for this run. Defaulting to baseline values", "run_id", *runIDStr)
		avgP99 = 1500.0 // default 1.5ms
		avgTPS = 5000.0 // default 5k TPS
	}

	// 3. Compute component scores using logarithmic decay for local setups
	// Latency Score = max(0, 100 - 20 * log10(max(1, p99_ms)))
	p99_ms := avgP99 / 1000.0
	if p99_ms < 1.0 {
		p99_ms = 1.0
	}
	latencyScore := 100.0 - 20.0*math.Log10(p99_ms)
	if latencyScore < 0.0 {
		latencyScore = 0.0
	}

	// Throughput Score = 100 * (1 - e^(-0.000032188 * TPS))
	throughputScore := 100.0 * (1.0 - math.Exp(-0.000032188*avgTPS))
	if throughputScore > 100.0 {
		throughputScore = 100.0
	}

	// Composite Score = 0.40 * Latency + 0.30 * Throughput + 0.30 * Correctness
	finalScore := 0.40*latencyScore + 0.30*throughputScore + 0.30*correctnessScore

	logger.Info("Computed scores successfully",
		"run_id", *runIDStr,
		"contestant_id", contestantID,
		"avg_p99_latency_us", avgP99,
		"avg_throughput_tps", avgTPS,
		"correctness_score", correctnessScore,
		"latency_score", latencyScore,
		"throughput_score", throughputScore,
		"final_score", finalScore,
	)

	// 4. Update the submissions table
	_, err = db.ExecContext(ctx, `
		INSERT INTO submissions (id, contestant_id, status, correctness_score, latency_score, throughput_score, raw_sustained_tps, final_score, created_at, updated_at)
		VALUES ($1, $2, 'finished', $3, $4, $5, $6, $7, now(), now())
		ON CONFLICT (id) DO UPDATE
		SET status = 'finished',
		    correctness_score = EXCLUDED.correctness_score,
		    latency_score = EXCLUDED.latency_score,
		    throughput_score = EXCLUDED.throughput_score,
		    raw_sustained_tps = EXCLUDED.raw_sustained_tps,
		    final_score = EXCLUDED.final_score,
		    updated_at = now()
	`, *runIDStr, contestantID, correctnessScore, latencyScore, throughputScore, avgTPS, finalScore)

	if err != nil {
		logger.Error("Failed to update submissions in database", "error", err)
		os.Exit(1)
	}

	// 5. Store score in Redis Leaderboard sorted set
	err = rdb.ZAdd(ctx, "leaderboard", redis.Z{
		Score:  finalScore,
		Member: contestantID,
	}).Err()
	if err != nil {
		logger.Error("Failed to write to Redis leaderboard sorted set", "error", err)
		os.Exit(1)
	}
	logger.Info("Leaderboard updated successfully in Redis", "contestant", contestantID, "score", finalScore)

	// 6. Publish score update to pub/sub channel for frontend pushing
	result := ScoreResult{
		RunID:            *runIDStr,
		ContestantID:     contestantID,
		P99LatencyUs:     avgP99,
		SustainedTPS:     avgTPS,
		CorrectnessScore: correctnessScore,
		LatencyScore:     latencyScore,
		ThroughputScore:  throughputScore,
		FinalScore:       finalScore,
		Timestamp:        time.Now(),
	}

	jsonBytes, err := json.Marshal(result)
	if err != nil {
		logger.Error("Failed to marshal score result", "error", err)
		os.Exit(1)
	}

	err = rdb.Publish(ctx, "leaderboard-updates", jsonBytes).Err()
	if err != nil {
		logger.Warn("Failed to publish leaderboard update to Redis channel", "error", err)
	}

	logger.Info("Scoring engine run completed successfully")
}
