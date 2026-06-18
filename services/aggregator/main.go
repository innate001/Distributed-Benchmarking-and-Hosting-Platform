package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
)

// TelemetryMessage represents the structured data from the telemetry.raw stream.
type TelemetryMessage struct {
	RunID       string
	OrderID     string
	Phase       string
	Type        string
	Side        string
	Status      string
	Price       float64
	Qty         int
	LatencyNs   int64
	TimestampNs int64
	Error       string
}

// WindowStats tracks rolling telemetry metrics inside a 1-second bucket.
type WindowStats struct {
	Latencies []float64 // in microseconds
	Total     int
	Errors    int
}

// MetricUpdate represents the latest rolling metric update pushed to Redis.
type MetricUpdate struct {
	RunID         string    `json:"run_id"`
	Time          time.Time `json:"time"`
	Phase         string    `json:"phase"`
	P50LatencyUs  float64   `json:"p50_latency_us"`
	P90LatencyUs  float64   `json:"p90_latency_us"`
	P99LatencyUs  float64   `json:"p99_latency_us"`
	ThroughputTPS int       `json:"throughput_tps"`
	ErrorRate     float64   `json:"error_rate"`
}

func main() {
	redisAddr := flag.String("redis", "localhost:6379", "Redis address")
	dbConn := flag.String("db", "postgres://iicpc:iicpc_secret@iicpc-postgres:5432/iicpc?sslmode=disable", "PostgreSQL database DSN")
	flag.Parse()

	// Initialize structured logger
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	logger.Info("Starting Stream Aggregator")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Connect to Redis
	rdb := redis.NewClient(&redis.Options{
		Addr: *redisAddr,
	})
	if err := rdb.Ping(ctx).Err(); err != nil {
		logger.Error("Failed to connect to Redis", "error", err)
		os.Exit(1)
	}
	logger.Info("Connected to Redis successfully")

	// Connect to TimescaleDB
	db, err := sql.Open("postgres", *dbConn)
	if err != nil {
		logger.Error("Failed to open DB connection", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		logger.Error("Failed to ping TimescaleDB", "error", err)
		os.Exit(1)
	}
	logger.Info("Connected to TimescaleDB successfully")

	// Create Redis Consumer Group if not exists
	const streamKey = "telemetry.raw"
	const groupName = "aggregator-group"
	const consumerName = "aggregator-worker-1"

	err = rdb.XGroupCreateMkStream(ctx, streamKey, groupName, "0").Err()
	if err != nil {
		if err.Error() != "BUSYGROUP Consumer Group name already exists" {
			logger.Warn("Consumer group creation warning", "error", err)
		}
	} else {
		logger.Info("Created Redis Consumer Group", "group", groupName)
	}

	// Graceful shutdown handling
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		logger.Info("Shutdown signal received, exiting gracefully...")
		cancel()
	}()

	// Windows maps: run_id -> second_timestamp -> WindowStats
	windows := make(map[string]map[int64]*WindowStats)
	maxEventSecs := make(map[string]int64)
	lastSeen := make(map[string]int64)
	var winMu sync.Mutex

	// Read loop
	logger.Info("Aggregator consumer loop started. Reading stream telemetry.raw...")
	for {
		select {
		case <-ctx.Done():
			logger.Info("Stopping consumer loop...")
			return
		default:
		}

		// Read up to 100 messages at a time, block for 2 seconds
		streams, err := rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    groupName,
			Consumer: consumerName,
			Streams:  []string{streamKey, ">"},
			Count:    100,
			Block:    2 * time.Second,
		}).Result()

		if err != nil {
			if err == redis.Nil {
				// No new messages, check if we need to flush older windows
				flushOldWindows(ctx, db, rdb, windows, maxEventSecs, lastSeen, &winMu, logger)
				continue
			}
			logger.Error("XReadGroup error", "error", err)
			time.Sleep(1 * time.Second)
			continue
		}

		for _, stream := range streams {
			for _, xMsg := range stream.Messages {
				msg := parseXMessage(xMsg.Values)
				if msg == nil {
					continue
				}

				// Bucket to integer second
				eventSec := msg.TimestampNs / 1e9

				// Key is run_id + phase to separate correctness and stress metrics
				windowKey := msg.RunID + "/" + msg.Phase
				if msg.Phase == "" {
					windowKey = msg.RunID + "/stress" // backward compat: treat no-phase as stress
				}

				winMu.Lock()
				if eventSec > maxEventSecs[windowKey] {
					maxEventSecs[windowKey] = eventSec
				}
				lastSeen[windowKey] = time.Now().Unix()

				if _, ok := windows[windowKey]; !ok {
					windows[windowKey] = make(map[int64]*WindowStats)
				}
				if _, ok := windows[windowKey][eventSec]; !ok {
					windows[windowKey][eventSec] = &WindowStats{
						Latencies: make([]float64, 0),
					}
				}

				stats := windows[windowKey][eventSec]
				stats.Total++
				if msg.Error != "" || msg.Status == "REJECTED" || msg.Status == "TIMEOUT" {
					stats.Errors++
				}
				// Latency in microseconds
				latencyUs := float64(msg.LatencyNs) / 1000.0
				stats.Latencies = append(stats.Latencies, latencyUs)
				winMu.Unlock()

				// Acknowledge the message
				rdb.XAck(ctx, streamKey, groupName, xMsg.ID)
			}
		}

		// Periodic flush of windows
		flushOldWindows(ctx, db, rdb, windows, maxEventSecs, lastSeen, &winMu, logger)
	}
}

func parseXMessage(values map[string]interface{}) *TelemetryMessage {
	runID, _ := values["run_id"].(string)
	orderID, _ := values["order_id"].(string)
	phase, _ := values["phase"].(string)
	oType, _ := values["type"].(string)
	side, _ := values["side"].(string)
	status, _ := values["status"].(string)
	priceStr, _ := values["price"].(string)
	qtyStr, _ := values["quantity"].(string)
	latencyStr, _ := values["latency_ns"].(string)
	timestampStr, _ := values["timestamp_ns"].(string)
	errStr, _ := values["error"].(string)

	if runID == "" || orderID == "" {
		return nil
	}

	price, _ := strconv.ParseFloat(priceStr, 64)
	qty, _ := strconv.Atoi(qtyStr)
	latencyNs, _ := strconv.ParseInt(latencyStr, 10, 64)
	timestampNs, _ := strconv.ParseInt(timestampStr, 10, 64)

	return &TelemetryMessage{
		RunID:       runID,
		OrderID:     orderID,
		Phase:       phase,
		Type:        oType,
		Side:        side,
		Status:      status,
		Price:       price,
		Qty:         qty,
		LatencyNs:   latencyNs,
		TimestampNs: timestampNs,
		Error:       errStr,
	}
}

// flushOldWindows checks if any window is complete and flushes it to TimescaleDB + Redis.
func flushOldWindows(ctx context.Context, db *sql.DB, rdb *redis.Client, windows map[string]map[int64]*WindowStats, maxEventSecs map[string]int64, lastSeen map[string]int64, mu *sync.Mutex, logger *slog.Logger) {
	mu.Lock()
	defer mu.Unlock()

	nowSec := time.Now().Unix()

	for windowKey, runWindows := range windows {
		// Parse the window key to extract run_id and phase
		// Format: runID/phase (e.g., "abc-123/stress")
		phase := "stress"
		runID := windowKey
		if slashIdx := strings.Index(windowKey, "/"); slashIdx >= 0 {
			runID = windowKey[:slashIdx]
			phase = windowKey[slashIdx+1:]
		}

		maxSec := maxEventSecs[windowKey]
		seen := lastSeen[windowKey]

		for sec, stats := range runWindows {
			// A window is considered complete if:
			// 1. The stream has advanced past this second (sec < maxSec - 1)
			// OR
			// 2. The stream has stopped sending messages for this run for > 3 seconds (nowSec > seen + 3)
			if sec < maxSec-1 || nowSec > seen+3 {
				// Flush window
				if len(stats.Latencies) > 0 {
					sort.Float64s(stats.Latencies)
					n := len(stats.Latencies)
					p50 := stats.Latencies[int(float64(n)*0.50)]
					p90 := stats.Latencies[int(float64(n)*0.90)]
					p99 := stats.Latencies[int(float64(n)*0.99)]
					tps := stats.Total
					errRate := float64(stats.Errors) / float64(stats.Total)

					windowTime := time.Unix(sec, 0)

					// 1. Write to TimescaleDB hypertable
					_, err := db.ExecContext(ctx, `
						INSERT INTO run_metrics (time, run_id, phase, p50_latency_us, p90_latency_us, p99_latency_us, throughput_tps, error_rate)
						VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
					`, windowTime, runID, phase, p50, p90, p99, tps, errRate)

					if err != nil {
						logger.Error("Failed to insert run metric to TimescaleDB", "run_id", runID, "phase", phase, "time", windowTime, "error", err)
					} else {
						logger.Info("Flushed metrics window",
							"run_id", runID,
							"phase", phase,
							"window_time", windowTime,
							"p50_us", p50,
							"p99_us", p99,
							"tps", tps,
							"error_rate", errRate,
						)
					}

					// 2. Cache rolling updates in Redis
					update := MetricUpdate{
						RunID:         runID,
						Time:          windowTime,
						Phase:         phase,
						P50LatencyUs:  p50,
						P90LatencyUs:  p90,
						P99LatencyUs:  p99,
						ThroughputTPS: tps,
						ErrorRate:     errRate,
					}
					jsonBytes, err := json.Marshal(update)
					if err == nil {
						rdb.Set(ctx, fmt.Sprintf("metrics:%s:%s:latest", runID, phase), jsonBytes, 0)
						rdb.Publish(ctx, "leaderboard-updates", jsonBytes)
					}
				}

				// Delete from active map to free memory
				delete(runWindows, sec)
			}
		}

		// Clean up run if empty and stream is idle
		if len(runWindows) == 0 && nowSec > seen+3 {
			delete(windows, windowKey)
			delete(maxEventSecs, windowKey)
			delete(lastSeen, windowKey)
		}
	}
}
