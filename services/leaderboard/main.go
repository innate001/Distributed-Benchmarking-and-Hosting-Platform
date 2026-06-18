package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // Allow connection from any origin
	},
}

// Hub manages active WebSocket clients
type Hub struct {
	clients    map[*websocket.Conn]bool
	clientsMu  sync.RWMutex
	logger     *slog.Logger
}

func NewHub(logger *slog.Logger) *Hub {
	return &Hub{
		clients: make(map[*websocket.Conn]bool),
		logger:  logger,
	}
}

func (h *Hub) Register(conn *websocket.Conn) {
	h.clientsMu.Lock()
	defer h.clientsMu.Unlock()
	h.clients[conn] = true
	h.logger.Info("New client connected", "addr", conn.RemoteAddr().String(), "active_clients", len(h.clients))
}

func (h *Hub) Unregister(conn *websocket.Conn) {
	h.clientsMu.Lock()
	defer h.clientsMu.Unlock()
	if _, ok := h.clients[conn]; ok {
		delete(h.clients, conn)
		conn.Close()
		h.logger.Info("Client disconnected", "addr", conn.RemoteAddr().String(), "active_clients", len(h.clients))
	}
}

func (h *Hub) Broadcast(msg []byte) {
	h.clientsMu.RLock()
	defer h.clientsMu.RUnlock()

	for conn := range h.clients {
		go func(c *websocket.Conn) {
			err := c.WriteMessage(websocket.TextMessage, msg)
			if err != nil {
				h.logger.Warn("Failed to send message to client, disconnecting", "addr", c.RemoteAddr().String(), "error", err)
				h.Unregister(c)
			}
		}(conn)
	}
}

// Submission represents a database record
type Submission struct {
	ID               string    `json:"id"`
	ContestantID     string    `json:"contestant_id"`
	Status           string    `json:"status"`
	CorrectnessScore float64   `json:"correctness_score"`
	LatencyScore     float64   `json:"latency_score"`
	ThroughputScore  float64   `json:"throughput_score"`
	RawSustainedTPS  float64   `json:"raw_sustained_tps"`
	FinalScore       float64   `json:"final_score"`
	CreatedAt        time.Time `json:"created_at"`
	ErrorMsg         *string   `json:"error_msg,omitempty"`
}

type InitPayload struct {
	Type        string       `json:"type"`
	Leaderboard []Submission `json:"leaderboard"`
	Recent      []Submission `json:"recent"`
}

func main() {
	port := flag.Int("port", 8082, "WebSocket server port")
	redisAddr := flag.String("redis", "localhost:6379", "Redis address")
	dbConn := flag.String("db", "postgres://iicpc:iicpc_secret@localhost:5432/iicpc?sslmode=disable", "PostgreSQL database DSN")
	flag.Parse()

	// Initialize structured logger
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	logger.Info("Starting WebSocket Leaderboard Server", "port", *port)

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

	// Connect to PostgreSQL
	db, err := sql.Open("postgres", *dbConn)
	if err != nil {
		logger.Error("Failed to open database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		logger.Error("Failed to ping PostgreSQL", "error", err)
		os.Exit(1)
	}
	logger.Info("Connected to PostgreSQL successfully")

	hub := NewHub(logger)

	// Subscribe to Redis pub/sub channel for updates
	pubsub := rdb.Subscribe(ctx, "leaderboard-updates")
	defer pubsub.Close()

	// Goroutine to consume Redis Pub/Sub events and broadcast to WebSocket clients
	go func() {
		logger.Info("Listening for Redis pub/sub updates on channel 'leaderboard-updates'...")
		ch := pubsub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-ch:
				logger.Info("Received Redis pub/sub update", "channel", msg.Channel)
				// We wrap the raw JSON published payload so the client knows how to handle it.
				// We inspect if it's a metric update or final scoring result based on content
				var temp map[string]interface{}
				if err := json.Unmarshal([]byte(msg.Payload), &temp); err != nil {
					logger.Error("Failed to parse pub/sub message payload", "error", err)
					continue
				}

				var wrappedType string
				if _, ok := temp["throughput_tps"]; ok {
					wrappedType = "metric_update"
				} else if _, ok := temp["final_score"]; ok {
					wrappedType = "final_score"
				} else if _, ok := temp["status"]; ok {
					wrappedType = "status_update"
				} else {
					wrappedType = "unknown"
				}

				wrappedMsg := map[string]interface{}{
					"type": wrappedType,
					"data": temp,
				}

				wrappedBytes, err := json.Marshal(wrappedMsg)
				if err != nil {
					logger.Error("Failed to marshal wrapped WS message", "error", err)
					continue
				}

				hub.Broadcast(wrappedBytes)
			}
		}
	}()

	// WebSocket request handler
	http.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			logger.Error("Failed to upgrade connection to WebSocket", "error", err)
			return
		}

		hub.Register(conn)

		// Fetch and send initial data to hydrate the frontend
		go func(c *websocket.Conn) {
			defer hub.Unregister(c)

			// 1. Fetch top scores for leaderboard
			leaderboardSubmissions, err := fetchLeaderboard(db)
			if err != nil {
				logger.Error("Failed to fetch initial leaderboard hydration", "error", err)
				return
			}

			// 2. Fetch 10 most recent submissions of any status
			recentSubmissions, err := fetchRecentSubmissions(db)
			if err != nil {
				logger.Error("Failed to fetch initial recent submissions hydration", "error", err)
				return
			}

			initData := InitPayload{
				Type:        "init",
				Leaderboard: leaderboardSubmissions,
				Recent:      recentSubmissions,
			}

			initBytes, err := json.Marshal(initData)
			if err != nil {
				logger.Error("Failed to marshal initial hydration payload", "error", err)
				return
			}

			if err := c.WriteMessage(websocket.TextMessage, initBytes); err != nil {
				logger.Warn("Failed to send initial hydration data to client", "error", err)
				return
			}

			// Keep connection open and read messages (discarding them since we only push)
			for {
				_, _, err := c.ReadMessage()
				if err != nil {
					break
				}
			}
		}(conn)
	})

	// Health check endpoint
	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"healthy"}`))
	})

	// Setup HTTP server
	serverAddr := fmt.Sprintf(":%d", *port)
	srv := &http.Server{
		Addr: serverAddr,
	}

	// Handle graceful shutdown signals
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		logger.Info("Shutdown signal received, shutting down HTTP server...")
		cancel()
		srv.Shutdown(context.Background())
	}()

	logger.Info("WebSocket server listening", "addr", serverAddr)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		logger.Error("HTTP server failed", "error", err)
		os.Exit(1)
	}

	logger.Info("Leaderboard Server stopped gracefully")
}

func fetchLeaderboard(db *sql.DB) ([]Submission, error) {
	rows, err := db.Query(`
		WITH RankedSubmissions AS (
			SELECT 
				id, 
				contestant_id, 
				status, 
				correctness_score, 
				latency_score, 
				throughput_score, 
				raw_sustained_tps,
				final_score, 
				created_at,
				ROW_NUMBER() OVER (PARTITION BY contestant_id ORDER BY final_score DESC, created_at DESC) as rn
			FROM submissions
			WHERE status = 'finished'
		)
		SELECT id, contestant_id, status, correctness_score, latency_score, throughput_score, raw_sustained_tps, final_score, created_at
		FROM RankedSubmissions
		WHERE rn = 1
		ORDER BY final_score DESC;
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Submission
	for rows.Next() {
		var s Submission
		err := rows.Scan(
			&s.ID,
			&s.ContestantID,
			&s.Status,
			&s.CorrectnessScore,
			&s.LatencyScore,
			&s.ThroughputScore,
			&s.RawSustainedTPS,
			&s.FinalScore,
			&s.CreatedAt,
		)
		if err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, nil
}

func fetchRecentSubmissions(db *sql.DB) ([]Submission, error) {
	rows, err := db.Query(`
		SELECT id, contestant_id, status, correctness_score, latency_score, throughput_score, raw_sustained_tps, final_score, created_at, error_msg
		FROM submissions
		ORDER BY created_at DESC
		LIMIT 15;
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Submission
	for rows.Next() {
		var s Submission
		err := rows.Scan(
			&s.ID,
			&s.ContestantID,
			&s.Status,
			&s.CorrectnessScore,
			&s.LatencyScore,
			&s.ThroughputScore,
			&s.RawSustainedTPS,
			&s.FinalScore,
			&s.CreatedAt,
			&s.ErrorMsg,
		)
		if err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, nil
}
