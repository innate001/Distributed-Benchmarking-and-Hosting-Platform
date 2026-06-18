package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/redis/go-redis/v9"
)

type SchedulerConfig struct {
	MinioEndpoint  string
	MinioAccessKey string
	MinioSecretKey string
	MinioBucket    string
	RedisAddr      string
	DBConn         string
	WorkspacePath  string
}

func main() {
	config := SchedulerConfig{}
	flag.StringVar(&config.MinioEndpoint, "minio-endpoint", "iicpc-minio:9000", "MinIO server endpoint")
	flag.StringVar(&config.MinioAccessKey, "minio-access", "minio_admin", "MinIO access key")
	flag.StringVar(&config.MinioSecretKey, "minio-secret", "minio_secret", "MinIO secret key")
	flag.StringVar(&config.MinioBucket, "minio-bucket", "submissions", "MinIO bucket name")
	flag.StringVar(&config.RedisAddr, "redis", "iicpc-redis:6379", "Redis server address")
	flag.StringVar(&config.DBConn, "db", "postgres://iicpc:iicpc_secret@iicpc-postgres:5432/iicpc?sslmode=disable", "PostgreSQL DSN")
	flag.StringVar(&config.WorkspacePath, "workspace", "c:\\Users\\Ido69\\OneDrive\\Desktop\\iicpc", "Workspace host directory")
	flag.Parse()

	// Initialize structured JSON logger
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	logger.Info("Starting Sandbox Scheduler daemon", "workspace", config.WorkspacePath)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Connect to Redis
	rdb := redis.NewClient(&redis.Options{
		Addr: config.RedisAddr,
	})
	if err := rdb.Ping(ctx).Err(); err != nil {
		logger.Error("Failed to connect to Redis", "error", err)
		os.Exit(1)
	}

	// Connect to MinIO
	minioClient, err := minio.New(config.MinioEndpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(config.MinioAccessKey, config.MinioSecretKey, ""),
		Secure: false,
	})
	if err != nil {
		logger.Error("Failed to initialize MinIO client", "error", err)
		os.Exit(1)
	}

	// Connect to PostgreSQL
	db, err := sql.Open("postgres", config.DBConn)
	if err != nil {
		logger.Error("Failed to open DB connection", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		logger.Error("Failed to ping DB", "error", err)
		os.Exit(1)
	}

	// Setup Redis pub/sub listener
	pubsub := rdb.Subscribe(ctx, "new-submissions")
	defer pubsub.Close()

	// Handle graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		logger.Info("Shutdown signal received. Exiting Scheduler...")
		cancel()
	}()

	// Start polling and listening loops
	go func() {
		// Run initial check for any missed queued submissions on startup
		processQueuedSubmissions(ctx, db, minioClient, rdb, &config, logger)

		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				processQueuedSubmissions(ctx, db, minioClient, rdb, &config, logger)
			}
		}
	}()

	logger.Info("Listening for new-submissions pub/sub events...")
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-ch:
			logger.Info("Received Redis pub/sub trigger for run_id", "run_id", msg.Payload)
			processQueuedSubmissions(ctx, db, minioClient, rdb, &config, logger)
		}
	}
}

func processQueuedSubmissions(ctx context.Context, db *sql.DB, minioClient *minio.Client, rdb *redis.Client, config *SchedulerConfig, logger *slog.Logger) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, contestant_id
		FROM submissions
		WHERE status = 'queued'
		ORDER BY created_at ASC
	`)
	if err != nil {
		logger.Error("Failed to query queued submissions", "error", err)
		return
	}
	defer rows.Close()

	var submissions []struct {
		ID           string
		ContestantID string
	}

	for rows.Next() {
		var sub struct {
			ID           string
			ContestantID string
		}
		if err := rows.Scan(&sub.ID, &sub.ContestantID); err != nil {
			logger.Error("Failed to scan submission row", "error", err)
			continue
		}
		submissions = append(submissions, sub)
	}

	for _, sub := range submissions {
		logger.Info("Processing queued submission", "run_id", sub.ID, "contestant_id", sub.ContestantID)
		runSubmissionSandbox(ctx, db, minioClient, rdb, sub.ID, sub.ContestantID, config, logger)
	}
}

func runSubmissionSandbox(ctx context.Context, db *sql.DB, minioClient *minio.Client, rdb *redis.Client, runID, contestantID string, config *SchedulerConfig, logger *slog.Logger) {
	// 1. Update status to 'deploying'
	updateRunStatus(db, rdb, runID, contestantID, "deploying", "", "", logger)

	// Create temp directory on the host to hold binary
	tempDir := filepath.Join(config.WorkspacePath, "tmp", "submissions", runID)
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		logger.Error("Failed to create temporary directory", "path", tempDir, "error", err)
		updateRunStatus(db, rdb, runID, contestantID, "failed", "", "Failed to initialize sandbox environment", logger)
		return
	}

	// Download binary from MinIO
	objectName := fmt.Sprintf("submissions/%s/binary", runID)
	tempBinaryPath := filepath.Join(tempDir, "binary")
	logger.Info("Downloading binary from MinIO", "objectName", objectName, "dest", tempBinaryPath)

	err := minioClient.FGetObject(ctx, config.MinioBucket, objectName, tempBinaryPath, minio.GetObjectOptions{})
	if err != nil {
		logger.Error("Failed to download binary from MinIO", "error", err)
		updateRunStatus(db, rdb, runID, contestantID, "failed", "", "Failed to download binary from storage", logger)
		return
	}

	// 2. Spin up Docker Contestant sandbox container
	containerName := fmt.Sprintf("contestant-%s", runID)
	volumeMount := fmt.Sprintf("%s/tmp/submissions/%s:/app", config.WorkspacePath, runID)
	// Replace Windows backslashes with forward slashes for Docker compatibility
	volumeMount = strings.ReplaceAll(volumeMount, "\\", "/")

	logger.Info("Starting contestant container in isolated bridge network", "name", containerName, "mount", volumeMount)

	// Use ubuntu:22.04 and make the binary executable
	dockerRunCmd := exec.Command("docker", "run", "-d",
		"--name", containerName,
		"--network", "infra_default",
		"-p", "8080", // map 8080 to random dynamic port on host
		"-v", volumeMount,
		"-w", "/app",
		"ubuntu:22.04",
		"sh", "-c", "chmod +x /app/binary && /app/binary --port 8080",
	)

	if out, err := dockerRunCmd.CombinedOutput(); err != nil {
		logger.Error("Failed to run contestant docker container", "error", err, "output", string(out))
		updateRunStatus(db, rdb, runID, contestantID, "failed", "", "Failed to initialize Docker sandbox container", logger)
		return
	}

	// Make sure we stop and clean up container on failure
	defer func() {
		logger.Info("Cleaning up contestant container", "name", containerName)
		exec.Command("docker", "rm", "-f", containerName).Run()
		// Clean up host temp directory
		os.RemoveAll(tempDir)
	}()

	// 3. Health check watchdog
	logger.Info("Running watchdog health checks against sandbox...")
	healthy := false
	var targetPort string

	// Find mapped host port
	for attempt := 1; attempt <= 30; attempt++ {
		select {
		case <-ctx.Done():
			return
		default:
		}

		portCmd := exec.Command("docker", "port", containerName, "8080")
		out, err := portCmd.CombinedOutput()
		if err == nil {
			parts := strings.Split(strings.TrimSpace(string(out)), ":")
			if len(parts) >= 2 {
				targetPort = parts[len(parts)-1]
				break
			}
		}
		time.Sleep(1 * time.Second)
	}

	if targetPort == "" {
		logger.Error("Failed to resolve mapped port for container")
		updateRunStatus(db, rdb, runID, contestantID, "failed", "", "Sandbox health check failed: port mapping unresolved", logger)
		return
	}

	logger.Info("Sandbox container port mapped", "host_port", targetPort)

	// Perform ping loops
	client := http.Client{Timeout: 1 * time.Second}
	var lastHealthErr error
	for attempt := 1; attempt <= 30; attempt++ {
		select {
		case <-ctx.Done():
			return
		default:
		}

		// Ping host mapped address
		resp, err := client.Get(fmt.Sprintf("http://localhost:%s/health", targetPort))
		if err == nil {
			if resp.StatusCode == http.StatusOK {
				bodyBytes, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				logger.Info("Sandbox health check passed", "body", string(bodyBytes))
				healthy = true
				break
			}
			resp.Body.Close()
			lastHealthErr = fmt.Errorf("unexpected status: %d", resp.StatusCode)
		} else {
			lastHealthErr = err
		}

		logger.Warn("Watchdog health check retry...", "attempt", attempt, "error", lastHealthErr)
		time.Sleep(1 * time.Second)
	}

	if !healthy {
		logger.Error("Contestant binary failed watchdog health check", "error", lastHealthErr)
		updateRunStatus(db, rdb, runID, contestantID, "failed", "", "Sandbox health check failed: process unresponsive or missing /health endpoint", logger)
		return
	}

	// 4. Update status to 'running' and save actual sandbox endpoint
	logger.Info("Sandbox is running and healthy, beginning load testing phase")
	wsTarget := fmt.Sprintf("ws://contestant-%s:8080/ws/orders", runID)
	updateRunStatus(db, rdb, runID, contestantID, "running", wsTarget, "", logger)

	// 5. Trigger Load Generator in two-phase pipeline
	// Phase A: Correctness Validation (1 bot, sequential, deterministic order)
	// Phase B: Stress Load Testing (N bots, concurrent, high throughput)
	//
	// Run load-generator directly using the pre-built binary so we can use
	// localhost addresses (same as the already-running local aggregator).
	// Docker-based approach is only used in production (Kubernetes).
	loadGenBinary := filepath.Join(config.WorkspacePath, "services", "load-generator", "load-generator")
	redisAddr := strings.Replace(config.RedisAddr, "iicpc-redis", "localhost", 1)
	// wsTarget for local dev: the contestant binary is on the Docker network, but
	// the load-generator runs on the host so we reach it via the host-mapped port.
	wsTargetLocal := fmt.Sprintf("ws://localhost:%s/ws/orders", targetPort)

	// Phase A: Correctness Validation — single sequential bot for deterministic fill comparison
	logger.Info("=== PHASE A: Correctness Validation (1 bot, sequential) ===")
	correctnessCmd := exec.Command(loadGenBinary,
		"--target", wsTargetLocal,
		"--redis", redisAddr,
		"--run-id", runID,
		"--bots", "1",
		"--phase", "correctness",
		"--trace", "standard",
	)
	correctnessCmd.Dir = filepath.Join(config.WorkspacePath, "services", "load-generator")

	logger.Info("Executing correctness phase", "cmd", correctnessCmd.String())
	correctnessOut, correctnessErr := correctnessCmd.CombinedOutput()
	if correctnessErr != nil {
		logger.Error("Correctness load phase failed", "error", correctnessErr, "output", string(correctnessOut))
		updateRunStatus(db, rdb, runID, contestantID, "failed", "", "Correctness load phase failed", logger)
		return
	}
	logger.Info("Correctness phase completed successfully", "output", string(correctnessOut))

	// Phase B: Stress Load Testing — concurrent bot fleet for latency/throughput measurement
	// Run directly using the pre-built binary. The already-running local aggregator
	// (go run main.go on localhost) will consume telemetry events and write to run_metrics.
	logger.Info("=== PHASE B: Stress Load Testing (10 bots, concurrent) ===")
	stressCmd := exec.Command(loadGenBinary,
		"--target", wsTargetLocal,
		"--redis", redisAddr,
		"--run-id", runID,
		"--bots", "10",
		"--phase", "stress",
		"--trace", "standard",
	)
	stressCmd.Dir = filepath.Join(config.WorkspacePath, "services", "load-generator")

	logger.Info("Executing stress phase", "cmd", stressCmd.String())
	stressOut, stressErr := stressCmd.CombinedOutput()
	if stressErr != nil {
		logger.Error("Stress load phase failed", "error", stressErr, "output", string(stressOut))
		updateRunStatus(db, rdb, runID, contestantID, "failed", "", "Stress load phase failed", logger)
		return
	}
	logger.Info("Stress phase completed successfully", "output", string(stressOut))

	// Wait for the local aggregator to flush its final 2-second rolling windows to TimescaleDB.
	// The aggregator flushes windows older than 2s, so we wait a bit longer to be safe.
	logger.Info("Waiting for aggregator to flush remaining metric windows...")
	time.Sleep(5 * time.Second)

	// 6. Update status to 'validating'
	updateRunStatus(db, rdb, runID, contestantID, "validating", "", "", logger)

	// 7. Invoke the Correctness Validator using the pre-built local binary
	validatorBinary := filepath.Join(config.WorkspacePath, "services", "validator", "validator-service")
	logger.Info("Spawning validator service...")
	validatorCmd := exec.Command(validatorBinary,
		"--run-id", runID,
		"--trace", "standard",
		"--db", strings.Replace(config.DBConn, "iicpc-postgres", "localhost", 1),
		"--redis", redisAddr,
	)
	validatorCmd.Dir = filepath.Join(config.WorkspacePath, "services", "validator")

	logger.Info("Executing correctness validator", "cmd", validatorCmd.String())
	valOut, valErr := validatorCmd.CombinedOutput()
	if valErr != nil {
		logger.Error("Correctness validation failed", "error", valErr, "output", string(valOut))
		updateRunStatus(db, rdb, runID, contestantID, "failed", "", "Fills validation phase failed", logger)
		return
	}

	logger.Info("Correctness validation finished successfully", "output", string(valOut))
}

type RunStatusUpdate struct {
	RunID        string    `json:"run_id"`
	ContestantID string    `json:"contestant_id"`
	Status       string    `json:"status"`
	EndpointURL  string    `json:"endpoint_url,omitempty"`
	ErrorMsg     string    `json:"error_msg,omitempty"`
	Timestamp    time.Time `json:"timestamp"`
}

func updateRunStatus(db *sql.DB, rdb *redis.Client, runID, contestantID, status, endpointURL, errorMsg string, logger *slog.Logger) {
	logger.Info("Updating run status", "run_id", runID, "status", status, "error", errorMsg)

	var err error
	if errorMsg != "" {
		_, err = db.Exec("UPDATE submissions SET status = $1, error_msg = $2, updated_at = now() WHERE id = $3", status, errorMsg, runID)
	} else if endpointURL != "" {
		_, err = db.Exec("UPDATE submissions SET status = $1, endpoint_url = $2, updated_at = now() WHERE id = $3", status, endpointURL, runID)
	} else {
		_, err = db.Exec("UPDATE submissions SET status = $1, updated_at = now() WHERE id = $2", status, runID)
	}

	if err != nil {
		logger.Error("Failed to update status in database", "run_id", runID, "status", status, "error", err)
	}

	// Publish to Redis channel leaderboard-updates
	update := RunStatusUpdate{
		RunID:        runID,
		ContestantID: contestantID,
		Status:       status,
		EndpointURL:  endpointURL,
		ErrorMsg:     errorMsg,
		Timestamp:    time.Now(),
	}

	jsonBytes, err := json.Marshal(update)
	if err != nil {
		logger.Error("Failed to marshal run status update", "error", err)
		return
	}

	err = rdb.Publish(context.Background(), "leaderboard-updates", jsonBytes).Err()
	if err != nil {
		logger.Warn("Failed to publish status update to Redis", "error", err)
	}
}
