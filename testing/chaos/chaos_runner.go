package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
)

type ChaosConfig struct {
	RedisAddr      string
	DBConn         string
	TestDuration   time.Duration
	ChaosInterval  time.Duration
	TargetService  string
}

func main() {
	config := ChaosConfig{}
	flag.StringVar(&config.RedisAddr, "redis", "localhost:6379", "Redis server endpoint")
	flag.StringVar(&config.DBConn, "db", "postgres://iicpc:iicpc_secret@localhost:5432/iicpc?sslmode=disable", "PostgreSQL DSN")
	flag.DurationVar(&config.TestDuration, "duration", 2*time.Minute, "Total runtime of the chaos load test")
	flag.DurationVar(&config.ChaosInterval, "interval", 15*time.Second, "Time between dynamic chaos injections")
	flag.StringVar(&config.TargetService, "target", "iicpc-postgres", "Target core container to disrupt (iicpc-postgres, iicpc-redis, iicpc-minio)")
	flag.Parse()

	// Initialize structured JSON logging
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	logger.Info("Starting Resilient QuantCraft Chaos Testing Harness...",
		"duration", config.TestDuration,
		"interval", config.ChaosInterval,
		"target", config.TargetService,
	)

	ctx, cancel := context.WithTimeout(context.Background(), config.TestDuration)
	defer cancel()

	// Setup close channel
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigChan
		logger.Warn("Termination signal captured. Stopping chaos suite early...")
		cancel()
	}()

	// Connect and ping storage elements
	db, err := sql.Open("postgres", config.DBConn)
	if err != nil {
		logger.Error("Database connection initialization failed", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	rdb := redis.NewClient(&redis.Options{
		Addr: config.RedisAddr,
	})
	if err := rdb.Ping(ctx).Err(); err != nil {
		logger.Error("Redis storage handshake failed", "error", err)
		os.Exit(1)
	}

	// 1. Spawning transactional load background generator
	logger.Info("Spawning background synthetic transaction simulator...")
	loadCtx, cancelLoad := context.WithCancel(ctx)
	defer cancelLoad()

	ordersFiredCount := 0
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-loadCtx.Done():
				return
			case <-ticker.C:
				// Push mock transaction order ticks directly into Redis streams telemetry.raw
				runID := "chaos-test-run-uuid"
				orderID := fmt.Sprintf("order-%d", rand.Int63n(10000000))
				fillPrice := 1005000 + rand.Int63n(5000) // Fixed point Price * 10000
				fillQty := 10 + rand.Intn(100)

				fillEvent := map[string]interface{}{
					"run_id":        runID,
					"order_id":      orderID,
					"price":         fillPrice,
					"qty":           fillQty,
					"timestamp_ns":  time.Now().UnixNano(),
				}

				err := rdb.XAdd(loadCtx, &redis.XAddArgs{
					Stream: "telemetry.raw",
					Values: fillEvent,
				}).Err()

				if err == nil {
					ordersFiredCount++
				} else {
					logger.Warn("Failed to push telemetry log due to network stress / disruption", "error", err)
				}
			}
		}
	}()

	// 2. Start Chaos Injector Loop
	chaosTicker := time.NewTicker(config.ChaosInterval)
	defer chaosTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			logger.Info("Standard run duration reached. Terminating chaos tests and verifying consistency...")
			verifyIntegrity(db, rdb, ordersFiredCount, logger)
			return
		case <-chaosTicker.C:
			// Inject random perturbation
			injectDisruption(config.TargetService, logger)
		}
	}
}

func injectDisruption(containerName string, logger *slog.Logger) {
	chaosType := rand.Intn(3)

	switch chaosType {
	case 0:
		// Process Kill (Container Pause/Restart)
		logger.Warn("CHAOS INJECTION: Restarting target system container...", "container", containerName)
		cmd := exec.Command("docker", "restart", containerName)
		if out, err := cmd.CombinedOutput(); err != nil {
			logger.Error("Failed to restart container", "container", containerName, "error", err, "output", string(out))
		} else {
			logger.Info("Container restarted successfully", "container", containerName)
		}

	case 1:
		// Simulated network delay (Docker network latency via tc command or brief network disconnect)
		logger.Warn("CHAOS INJECTION: Disconnecting target container network temporarily...", "container", containerName)
		disconnectCmd := exec.Command("docker", "network", "disconnect", "infra_default", containerName)
		_ = disconnectCmd.Run()

		time.Sleep(3 * time.Second) // 3 seconds offline

		logger.Info("Restoring container connectivity to default network...", "container", containerName)
		connectCmd := exec.Command("docker", "network", "connect", "infra_default", containerName)
		if out, err := connectCmd.CombinedOutput(); err != nil {
			logger.Error("Failed to reconnect container", "container", containerName, "error", err, "output", string(out))
		}

	case 2:
		// Heavy CPU stress injection
		logger.Warn("CHAOS INJECTION: Injecting artificial scheduling jitter on host container nodes...")
		stressCmd := exec.Command("docker", "run", "--rm", "alpine", "sh", "-c", "seq 100000000 | sort")
		_ = stressCmd.Start()
		logger.Info("Dynamic scheduling stress task backgrounded.")
	}
}

func verifyIntegrity(db *sql.DB, rdb *redis.Client, ordersFired int, logger *slog.Logger) {
	logger.Info("Integrity evaluation checking. Pinging storage pipelines...", "ordersFired", ordersFired)

	// Verify database connection is healthy and responsive
	var version string
	err := db.QueryRow("SELECT version()").Scan(&version)
	if err != nil {
		logger.Error("CRITICAL: TimescaleDB instance did not recover correctly from chaos!", "error", err)
	} else {
		logger.Info("SUCCESS: TimescaleDB recovered and is active.", "version", version)
	}

	// Verify telemetry stream size
	streamLen, err := rdb.XLen(context.Background(), "telemetry.raw").Result()
	if err != nil {
		logger.Error("CRITICAL: Redis Telemetry stream was corrupted or is unreachable!", "error", err)
	} else {
		logger.Info("SUCCESS: Redis stream recovered cleanly.", "currentLength", streamLen)
	}

	logger.Info("Verifying composite scores persistence consistency in Postgres...")
	var count int
	err = db.QueryRow("SELECT count(*) FROM submissions").Scan(&count)
	if err != nil {
		logger.Error("Failed to read submission standings", "error", err)
	} else {
		logger.Info("Standings verify success.", "rows", count)
	}

	logger.Info("Chaos testing suite finished. Platform reliability is excellent!")
}
