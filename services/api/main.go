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
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/redis/go-redis/v9"
)

type SubmissionResponse struct {
	RunID string `json:"run_id"`
}

type StatusResponse struct {
	RunID            string     `json:"run_id"`
	ContestantID     string     `json:"contestant_id"`
	Status           string     `json:"status"`
	CorrectnessScore *float64   `json:"correctness_score,omitempty"`
	LatencyScore     *float64   `json:"latency_score,omitempty"`
	ThroughputScore  *float64   `json:"throughput_score,omitempty"`
	FinalScore       *float64   `json:"final_score,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type APIConfig struct {
	Port         int
	MinioEndpoint string
	MinioAccessKey string
	MinioSecretKey string
	MinioBucket  string
	RedisAddr    string
	DBConn       string
}

func main() {
	config := APIConfig{}
	flag.IntVar(&config.Port, "port", 8081, "Port to run the Submission API on")
	flag.StringVar(&config.MinioEndpoint, "minio-endpoint", "iicpc-minio:9000", "MinIO server endpoint")
	flag.StringVar(&config.MinioAccessKey, "minio-access", "minio_admin", "MinIO access key")
	flag.StringVar(&config.MinioSecretKey, "minio-secret", "minio_secret", "MinIO secret key")
	flag.StringVar(&config.MinioBucket, "minio-bucket", "submissions", "MinIO bucket name")
	flag.StringVar(&config.RedisAddr, "redis", "iicpc-redis:6379", "Redis server address")
	flag.StringVar(&config.DBConn, "db", "postgres://iicpc:iicpc_secret@iicpc-postgres:5432/iicpc?sslmode=disable", "PostgreSQL DSN")
	flag.Parse()

	// Setup structured JSON logger
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	logger.Info("Starting Submission API server", "port", config.Port)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Initialize MinIO client
	minioClient, err := minio.New(config.MinioEndpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(config.MinioAccessKey, config.MinioSecretKey, ""),
		Secure: false,
	})
	if err != nil {
		logger.Error("Failed to initialize MinIO client", "error", err)
		os.Exit(1)
	}

	// Initialize Redis
	rdb := redis.NewClient(&redis.Options{
		Addr: config.RedisAddr,
	})
	if err := rdb.Ping(ctx).Err(); err != nil {
		logger.Error("Failed to connect to Redis", "error", err)
		os.Exit(1)
	}

	// Initialize PostgreSQL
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

	// CORS middleware: allows the React frontend (running on a different port)
	// to make cross-origin requests to this API server.
	corsMiddleware := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept")

			// Handle preflight OPTIONS requests immediately
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}

	// HTTP Routing
	mux := http.NewServeMux()

	// GET /health
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"healthy"}`))
	})

	// POST /api/submissions
	mux.HandleFunc("/api/submissions", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		logger.Info("Received request for new submission upload")

		// Limit upload size to 50MB
		r.Body = http.MaxBytesReader(w, r.Body, 50*1024*1024)
		if err := r.ParseMultipartForm(50 * 1024 * 1024); err != nil {
			logger.Warn("Failed to parse multipart form or file too large", "error", err)
			http.Error(w, "Multipart form parsing failed or file too large (max 50MB)", http.StatusBadRequest)
			return
		}

		contestantID := r.FormValue("contestant_id")
		if contestantID == "" {
			logger.Warn("Missing required contestant_id field")
			http.Error(w, "Missing required contestant_id parameter", http.StatusBadRequest)
			return
		}

		file, _, err := r.FormFile("file")
		if err != nil {
			logger.Warn("Failed to retrieve file from form", "error", err)
			http.Error(w, "Failed to retrieve uploaded file", http.StatusBadRequest)
			return
		}
		defer file.Close()

		// Read first 4 bytes to verify ELF header
		header := make([]byte, 4)
		_, err = io.ReadFull(file, header)
		if err != nil {
			logger.Warn("Failed to read file header", "error", err)
			http.Error(w, "Failed to read file header", http.StatusBadRequest)
			return
		}

		// Verify ELF signature: 0x7f 'E' 'L' 'F'
		if header[0] != 0x7f || header[1] != 'E' || header[2] != 'L' || header[3] != 'F' {
			logger.Warn("Uploaded file is not a valid ELF binary", "header", fmt.Sprintf("%x", header))
			http.Error(w, "Invalid binary format: only Linux ELF binaries are allowed", http.StatusBadRequest)
			return
		}

		// Seek back to start of file for uploading
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			logger.Error("Failed to seek to start of file", "error", err)
			http.Error(w, "Internal server error during upload preparation", http.StatusInternalServerError)
			return
		}

		// Generate run ID
		runID := uuid.New().String()

		// Store in MinIO
		objectName := fmt.Sprintf("submissions/%s/binary", runID)
		logger.Info("Uploading binary to MinIO", "bucket", config.MinioBucket, "object", objectName)

		_, err = minioClient.PutObject(r.Context(), config.MinioBucket, objectName, file, -1, minio.PutObjectOptions{
			ContentType: "application/octet-stream",
		})
		if err != nil {
			logger.Error("Failed to upload binary to MinIO", "error", err)
			http.Error(w, "Failed to upload binary to storage", http.StatusInternalServerError)
			return
		}

		// Insert row into PostgreSQL submissions table
		logger.Info("Inserting new run row in PostgreSQL submissions table", "run_id", runID, "contestant_id", contestantID)
		_, err = db.ExecContext(r.Context(), `
			INSERT INTO submissions (id, contestant_id, status, created_at, updated_at)
			VALUES ($1, $2, 'queued', now(), now())
		`, runID, contestantID)
		if err != nil {
			logger.Error("Failed to insert submission into PostgreSQL", "error", err)
			// Attempt to clean up object from MinIO
			_ = minioClient.RemoveObject(r.Context(), config.MinioBucket, objectName, minio.RemoveObjectOptions{})
			http.Error(w, "Database error recording submission", http.StatusInternalServerError)
			return
		}

		// Publish run_id to Redis pub/sub channel new-submissions
		logger.Info("Publishing new-submissions notification", "run_id", runID)
		err = rdb.Publish(r.Context(), "new-submissions", runID).Err()
		if err != nil {
			logger.Warn("Failed to publish to Redis new-submissions channel", "error", err)
			// Non-fatal, scheduler also polls
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(SubmissionResponse{RunID: runID})
	})

	// GET /api/submissions/:id/status
	mux.HandleFunc("/api/submissions/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// Simple route extraction of ID from URL: /api/submissions/{id}/status
		path := r.URL.Path
		const pathPrefix = "/api/submissions/"
		if len(path) <= len(pathPrefix) {
			http.Error(w, "Submission ID is required", http.StatusBadRequest)
			return
		}

		runID := path[len(pathPrefix):]
		// Remove suffix if it has /status
		const statusSuffix = "/status"
		if len(runID) > len(statusSuffix) && runID[len(runID)-len(statusSuffix):] == statusSuffix {
			runID = runID[:len(runID)-len(statusSuffix)]
		}

		// Query submissions table
		var resp StatusResponse
		var correctnessVal, latencyVal, throughputVal, finalVal sql.NullFloat64

		err := db.QueryRowContext(r.Context(), `
			SELECT id, contestant_id, status, correctness_score, latency_score, throughput_score, final_score, created_at, updated_at
			FROM submissions
			WHERE id = $1
		`, runID).Scan(
			&resp.RunID,
			&resp.ContestantID,
			&resp.Status,
			&correctnessVal,
			&latencyVal,
			&throughputVal,
			&finalVal,
			&resp.CreatedAt,
			&resp.UpdatedAt,
		)

		if err != nil {
			if err == sql.ErrNoRows {
				logger.Warn("Submission not found", "run_id", runID)
				http.Error(w, "Submission not found", http.StatusNotFound)
			} else {
				logger.Error("Failed to query submission status", "error", err)
				http.Error(w, "Database error querying status", http.StatusInternalServerError)
			}
			return
		}

		if correctnessVal.Valid {
			resp.CorrectnessScore = &correctnessVal.Float64
		}
		if latencyVal.Valid {
			resp.LatencyScore = &latencyVal.Float64
		}
		if throughputVal.Valid {
			resp.ThroughputScore = &throughputVal.Float64
		}
		if finalVal.Valid {
			resp.FinalScore = &finalVal.Float64
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	})

	server := &http.Server{
		Addr:         fmt.Sprintf(":%d", config.Port),
		Handler:      corsMiddleware(mux),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
	}

	// Graceful shutdown handling
	go func() {
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
		<-sigChan

		logger.Info("Shutting down Submission API server...")
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()

		_ = server.Shutdown(shutdownCtx)
	}()

	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		logger.Error("Submission API server failed", "error", err)
		os.Exit(1)
	}

	logger.Info("Submission API server stopped cleanly")
}
