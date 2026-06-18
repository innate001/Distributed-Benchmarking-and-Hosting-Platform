package main

import (
	"context"
	"database/sql"
	"flag"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
)

type ExpectedFill struct {
	OrderID      string
	MatchOrderID string
	Price        int64
	Qty          int
}

type MatchFill struct {
	MatchOrderID string
	Price        int64
	Qty          int
}

func main() {
	runIDStr := flag.String("run-id", "", "The UUID of the contestant run to validate")
	traceName := flag.String("trace", "standard", "Name of the trace profile used")
	redisAddr := flag.String("redis", "iicpc-redis:6379", "Redis address")
	dbConn := flag.String("db", "postgres://iicpc:iicpc_secret@iicpc-postgres:5432/iicpc?sslmode=disable", "PostgreSQL database DSN")
	flag.Parse()

	// Initialize structured logger
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if *runIDStr == "" {
		logger.Error("Missing required parameter: --run-id")
		os.Exit(1)
	}

	logger.Info("Starting Correctness Validator", "run_id", *runIDStr, "trace", *traceName)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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

	// 1. Fetch expected fills from PostgreSQL expected_fills table
	logger.Info("Fetching expected fills from PostgreSQL for trace", "trace", *traceName)
	rows, err := db.QueryContext(ctx, `
		SELECT order_id, match_order_id, expected_price, expected_qty
		FROM expected_fills
		WHERE trace_id = $1
		ORDER BY order_index ASC
	`, *traceName)
	if err != nil {
		logger.Error("Failed to query expected fills", "error", err)
		os.Exit(1)
	}
	defer rows.Close()

	expectedFillsMap := make(map[string][]MatchFill)
	totalExpectedFills := 0

	for rows.Next() {
		var fill ExpectedFill
		if err := rows.Scan(&fill.OrderID, &fill.MatchOrderID, &fill.Price, &fill.Qty); err != nil {
			logger.Error("Failed to scan expected fill row", "error", err)
			os.Exit(1)
		}
		expectedFillsMap[fill.OrderID] = append(expectedFillsMap[fill.OrderID], MatchFill{
			MatchOrderID: fill.MatchOrderID,
			Price:        fill.Price,
			Qty:          fill.Qty,
		})
		totalExpectedFills++
	}

	logger.Info("Loaded expected fills", "unique_orders", len(expectedFillsMap), "total_expected_fills", totalExpectedFills)

	// 2. Fetch actual fills from Redis Stream telemetry.raw
	logger.Info("Reading raw telemetry stream from Redis")
	streamEntries, err := rdb.XRange(ctx, "telemetry.raw", "-", "+").Result()
	if err != nil {
		logger.Error("Failed to read Redis stream telemetry.raw", "error", err)
		os.Exit(1)
	}

	actualFillsMap := make(map[string][]MatchFill)
	totalActualFills := 0

	for _, entry := range streamEntries {
		vals := entry.Values
		entryRunID, ok1 := vals["run_id"].(string)
		orderID, ok2 := vals["order_id"].(string)
		matchOrderID, _ := vals["match_order_id"].(string)   // empty string for backward compat with old stream entries
		phase, _ := vals["phase"].(string)                   // empty string = backward compat (include all phases)
		status, ok3 := vals["status"].(string)
		priceStr, ok4 := vals["price"].(string)
		qtyStr, ok5 := vals["quantity"].(string)

		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
			continue
		}

		// Filter for our target run_id
		if entryRunID != *runIDStr {
			continue
		}

		// Only validate fills from the correctness phase
		if phase != "" && phase != "correctness" {
			continue
		}

		// We only compare execution reports with filled status
		if status != "FILLED" {
			continue
		}

		// Convert actual price (string representing float) to fixed-point int64
		priceFloat, err := strconv.ParseFloat(priceStr, 64)
		if err != nil {
			logger.Warn("Failed to parse price float in stream", "price", priceStr, "error", err)
			continue
		}
		priceFixed := int64(math.Round(priceFloat * 10000.0))

		// Convert qty (string) to int
		qty, err := strconv.Atoi(qtyStr)
		if err != nil {
			logger.Warn("Failed to parse quantity int in stream", "qty", qtyStr, "error", err)
			continue
		}

		actualFillsMap[orderID] = append(actualFillsMap[orderID], MatchFill{
			MatchOrderID: matchOrderID,
			Price:        priceFixed,
			Qty:          qty,
		})
		totalActualFills++
	}

	logger.Info("Loaded actual fills from telemetry", "unique_orders", len(actualFillsMap), "total_actual_fills", totalActualFills)

	// 3. Compute exact multi-level intersections
	totalMatches := 0
	for orderID, expFills := range expectedFillsMap {
		actFills, exists := actualFillsMap[orderID]
		if !exists {
			continue
		}
		totalMatches += matchFills(expFills, actFills)
	}

	// 4. Calculate correctness percentage
	var correctnessScore float64
	if totalExpectedFills == 0 {
		if totalActualFills == 0 {
			correctnessScore = 100.0
		} else {
			correctnessScore = 0.0
		}
	} else {
		correctnessScore = (float64(totalMatches) / float64(totalExpectedFills)) * 100.0
	}

	if correctnessScore > 100.0 {
		correctnessScore = 100.0
	}
	if correctnessScore < 0.0 {
		correctnessScore = 0.0
	}

	logger.Info("Validation comparison complete",
		"total_expected_fills", totalExpectedFills,
		"total_actual_fills", totalActualFills,
		"total_matched_fills", totalMatches,
		"correctness_score", correctnessScore,
	)

	// 5. Update submissions table in PostgreSQL
	logger.Info("Updating database with correctness score...")
	_, err = db.ExecContext(ctx, `
		UPDATE submissions
		SET correctness_score = $1, status = 'validating_complete', updated_at = now()
		WHERE id = $2
	`, correctnessScore, *runIDStr)
	if err != nil {
		logger.Error("Failed to update correctness score in PostgreSQL", "error", err)
		os.Exit(1)
	}

	// 6. Invoke the Scoring Engine to compute final metrics
	logger.Info("Invoking composite scoring engine...")

	// Find the scoring binary relative to this binary's location
	execPath, _ := os.Executable()
	execDir := filepath.Dir(execPath)
	// validator-service lives in services/validator/, scoring lives in services/scoring/
	scoringBinary := filepath.Join(execDir, "..", "scoring", "scoring")

	scoringCmd := exec.Command(scoringBinary,
		"--run-id", *runIDStr,
		"--redis", *redisAddr,
		"--db", *dbConn,
	)

	out, err := scoringCmd.CombinedOutput()
	if err != nil {
		logger.Error("Scoring engine execution failed", "error", err, "output", string(out))
		os.Exit(1)
	}

	logger.Info("Scoring engine executed successfully!", "output", string(out))
	logger.Info("Validation and scoring process completed successfully")
}

// matchFills performs a strict positional element-wise comparison of two multi-fill lists.
// Expected fills are ordered by order_index (FIFO sequence). Actual fills are ordered by arrival.
// Each position must match on MatchOrderID, Price, and Qty for the fill to count as correct.
func matchFills(expected, actual []MatchFill) int {
	matches := 0
	n := len(expected)
	if len(actual) < n {
		n = len(actual)
	}

	for i := 0; i < n; i++ {
		exp := expected[i]
		act := actual[i]
		if exp.MatchOrderID == act.MatchOrderID && exp.Price == act.Price && exp.Qty == act.Qty {
			matches++
		}
	}

	return matches
}
