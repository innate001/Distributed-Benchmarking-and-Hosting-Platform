package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

// Order represents an order in the trace profile.
type Order struct {
	OrderID    string  `json:"order_id"`
	Type       string  `json:"type"` // LIMIT, MARKET, CANCEL
	Side       string  `json:"side"` // BUY, SELL
	Price      float64 `json:"price"`
	Quantity   int     `json:"quantity"`
	SequenceNo int     `json:"sequence_no"`
}

// OrderResponse represents the contestant's response.
type OrderResponse struct {
	OrderID      string  `json:"order_id"`
	MatchOrderID string  `json:"match_order_id"`
	Status       string  `json:"status"` // FILLED, CANCELLED, REJECTED
	FillPrice    float64 `json:"fill_price"`
	FillQty      int     `json:"fill_qty"`
	TimestampNs  int64   `json:"timestamp_ns"`
}

// TelemetryEvent represents the recorded telemetry to be sent to Redis Stream.
type TelemetryEvent struct {
	OrderID      string
	MatchOrderID string
	Phase        string
	Type         string
	Side         string
	Status       string
	Price        float64
	Qty          int
	Latency      time.Duration
	Timestamp    time.Time
	Error        string
}

func main() {
	targetURLStr := flag.String("target", "ws://localhost:8080/ws/orders", "Target WebSocket URL")
	traceName := flag.String("trace", "standard", "Name of the trace profile to run")
	redisAddr := flag.String("redis", "localhost:6379", "Redis address")
	botCount := flag.Int("bots", 1, "Number of concurrent bot connections")
	runIDStr := flag.String("run-id", "", "Optional run UUID. If empty, a new one is generated.")
	rateLimit := flag.Int("rate", 0, "Target overall transactions per second (0 = unlimited)")
	phase := flag.String("phase", "correctness", "Test phase: 'correctness' (1 bot, sequential) or 'stress' (multi-bot, concurrent)")
	flag.Parse()

	// Initialize structured logger
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	// Determine Run ID
	runID := *runIDStr
	if runID == "" {
		runID = uuid.New().String()
	}

	logger.Info("Starting Load Generator",
		"run_id", runID,
		"target", *targetURLStr,
		"trace", *traceName,
		"bots", *botCount,
		"rate_limit", *rateLimit,
	)

	// Connect to Redis
	logger.Info("Connecting to Redis", "addr", *redisAddr)
	rdb := redis.NewClient(&redis.Options{
		Addr: *redisAddr,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Verify Redis connection
	if err := rdb.Ping(ctx).Err(); err != nil {
		logger.Error("Failed to connect to Redis", "error", err)
		os.Exit(1)
	}
	logger.Info("Connected to Redis successfully")

	// 1. Fetch trace orders from Redis
	logger.Info("Loading trace orders into memory", "trace", *traceName)
	orders, err := loadTraceFromRedis(ctx, rdb, *traceName, logger)
	if err != nil {
		logger.Warn("Failed to load trace from Redis, attempting to load from JSON file fallback", "error", err)
		orders, err = loadTraceFromFile(*traceName)
		if err != nil {
			logger.Error("Failed to load trace from file fallback", "error", err)
			os.Exit(1)
		}
	}
	logger.Info("Trace orders loaded into memory", "count", len(orders))

	if len(orders) == 0 {
		logger.Error("No orders loaded, exiting")
		os.Exit(1)
	}

	// 2. Setup Telemetry processing channel and pipeline publisher
	telemetryChan := make(chan TelemetryEvent, 100000)
	var telemetryWG sync.WaitGroup
	telemetryWG.Add(1)
	go func() {
		defer telemetryWG.Done()
		publishTelemetryBatch(ctx, rdb, runID, telemetryChan, logger)
	}()

	// 3. Prepare WebSocket connection configuration
	parsedURL, err := url.Parse(*targetURLStr)
	if err != nil {
		logger.Error("Invalid target URL", "url", *targetURLStr, "error", err)
		os.Exit(1)
	}

	// Create shared order channel
	ordersChan := make(chan Order, len(orders))
	for _, order := range orders {
		ordersChan <- order
	}
	close(ordersChan)

	// Set up signal context for graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		logger.Info("Signal received, cancelling operations...")
		cancel()
	}()

	startTime := time.Now()

	// 4. Start Bot fleet workers
	var botsWG sync.WaitGroup
	logger.Info("Spawning bot workers", "count", *botCount)

	// For rate limiting: simple token bucket
	var rateLimiter <-chan time.Time
	if *rateLimit > 0 {
		interval := time.Second / time.Duration(*rateLimit)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		rateLimiter = ticker.C
	}

	var failedBots atomic.Int32
	for i := 0; i < *botCount; i++ {
		botsWG.Add(1)
		go func(workerID int) {
			defer botsWG.Done()
			runBotWorker(ctx, workerID, parsedURL, ordersChan, telemetryChan, rateLimiter, *phase, logger, &failedBots)
		}(i)
	}

	// Wait for all bots to finish sending and reading responses
	botsWG.Wait()
	logger.Info("All bot workers completed processing")

	if failedBots.Load() > 0 {
		logger.Error("Load test failed due to bot connection failures", "failed_bots", failedBots.Load())
		os.Exit(1)
	}

	// Close telemetry channel and wait for publisher to flush remaining events
	close(telemetryChan)
	telemetryWG.Wait()

	duration := time.Since(startTime)
	tps := float64(len(orders)) / duration.Seconds()
	logger.Info("Load test run complete",
		"run_id", runID,
		"duration_sec", duration.Seconds(),
		"orders_sent", len(orders),
		"throughput_tps", tps,
	)
}

// loadTraceFromRedis reads all trace chunks from Redis.
func loadTraceFromRedis(ctx context.Context, rdb *redis.Client, traceName string, logger *slog.Logger) ([]Order, error) {
	metaKey := fmt.Sprintf("trace:%s:metadata", traceName)
	meta, err := rdb.HGetAll(ctx, metaKey).Result()
	if err != nil {
		return nil, err
	}

	if len(meta) == 0 {
		return nil, fmt.Errorf("no metadata found for trace %s", traceName)
	}

	chunksCountStr, ok := meta["chunks"]
	if !ok {
		return nil, fmt.Errorf("metadata missing 'chunks' count")
	}

	chunksCount, err := strconv.Atoi(chunksCountStr)
	if err != nil {
		return nil, fmt.Errorf("invalid chunk count: %v", err)
	}

	var orders []Order
	for i := 0; i < chunksCount; i++ {
		listKey := fmt.Sprintf("trace:%s:chunk_%d", traceName, i)
		chunkJSONs, err := rdb.LRange(ctx, listKey, 0, -1).Result()
		if err != nil {
			return nil, fmt.Errorf("failed to read chunk %d: %v", i, err)
		}

		for _, oJSON := range chunkJSONs {
			var order Order
			if err := json.Unmarshal([]byte(oJSON), &order); err != nil {
				return nil, fmt.Errorf("failed to unmarshal order JSON: %v", err)
			}
			orders = append(orders, order)
		}
	}

	return orders, nil
}

// loadTraceFromFile is a fallback that loads a trace JSON from disk.
func loadTraceFromFile(traceName string) ([]Order, error) {
	filePath := fmt.Sprintf("docs/load-profiles/%s.json", traceName)
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}

	var orders []Order
	if err := json.Unmarshal(data, &orders); err != nil {
		return nil, err
	}

	return orders, nil
}

// runBotWorker runs a single WebSocket bot connection.
func runBotWorker(ctx context.Context, workerID int, targetURL *url.URL, ordersChan <-chan Order, telemetryChan chan<- TelemetryEvent, rateLimiter <-chan time.Time, phase string, logger *slog.Logger, failedBots *atomic.Int32) {
	// Attempt connection with retry
	var conn *websocket.Conn
	var err error

	dialer := websocket.Dialer{
		HandshakeTimeout: 5 * time.Second,
	}

	for attempt := 1; attempt <= 5; attempt++ {
		select {
		case <-ctx.Done():
			return
		default:
		}

		conn, _, err = dialer.Dial(targetURL.String(), nil)
		if err == nil {
			break
		}

		logger.Warn("Bot worker failed to connect, retrying...", "worker_id", workerID, "attempt", attempt, "error", err)
		time.Sleep(time.Duration(attempt) * time.Second)
	}

	if err != nil {
		logger.Error("Bot worker failed to connect after retries, aborting", "worker_id", workerID, "error", err)
		failedBots.Add(1)
		return
	}
	defer conn.Close()

	logger.Info("Bot worker connected", "worker_id", workerID)

	// Keep track of sent times locally to measure latency
	var sentTimes sync.Map
	var activeSends sync.WaitGroup

	// Reader loop
	readerCtx, cancelReader := context.WithCancel(ctx)
	defer cancelReader()

	go func() {
		defer cancelReader()
		for {
			select {
			case <-readerCtx.Done():
				return
			default:
			}

			_, msgBytes, err := conn.ReadMessage()
			if err != nil {
				if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
					logger.Warn("Bot worker read connection closed unexpectedly", "worker_id", workerID, "error", err)
				}
				return
			}

			var resp OrderResponse
			if err := json.Unmarshal(msgBytes, &resp); err != nil {
				logger.Warn("Bot worker failed to decode response", "worker_id", workerID, "error", err)
				continue
			}

			recvTime := time.Now()

			var keySuffix string
			if resp.Status == "CANCELLED" {
				keySuffix = "_cancel"
			} else {
				keySuffix = "_active"
			}

			// Match sent order to compute latency
			val, ok := sentTimes.Load(resp.OrderID + keySuffix)
			if !ok {
				// Fallback: If a cancel was REJECTED, its status is REJECTED but it was stored as _cancel
				if keySuffix == "_active" {
					keySuffix = "_cancel"
					val, ok = sentTimes.Load(resp.OrderID + keySuffix)
				}
			}

			if ok {
				sentOrder := val.(Order)
				
				if resp.Status == "FILLED" {
					sentOrder.Quantity -= resp.FillQty
				}

				var sendTime interface{}
				if sentOrder.Quantity <= 0 || resp.Status == "CANCELLED" || resp.Status == "REJECTED" || resp.Status == "NEW" {
					sentTimes.Delete(resp.OrderID + keySuffix)
					sendTime, _ = sentTimes.LoadAndDelete(resp.OrderID + keySuffix + "_time")
					activeSends.Done()
				} else {
					sentTimes.Store(resp.OrderID + keySuffix, sentOrder)
					sendTime, _ = sentTimes.Load(resp.OrderID + keySuffix + "_time")
				}

				var duration time.Duration
				if sendTime != nil {
					duration = recvTime.Sub(sendTime.(time.Time))
				}

			telemetryChan <- TelemetryEvent{
				OrderID:      resp.OrderID,
				MatchOrderID: resp.MatchOrderID,
				Phase:        phase,
				Type:         sentOrder.Type,
				Side:         sentOrder.Side,
				Status:       resp.Status,
				Price:        resp.FillPrice,
				Qty:          resp.FillQty,
				Latency:      duration,
				Timestamp:    recvTime,
			}
			}
		}
	}()

	// Writer loop
	for order := range ordersChan {
		select {
		case <-ctx.Done():
			return
		case <-readerCtx.Done():
			// The reader has exited due to socket closure; stop writing
			logger.Error("WS connection closed on read, stopping worker write loop", "worker_id", workerID)
			return
		default:
		}

		// Rate limiting
		if rateLimiter != nil {
			<-rateLimiter
		}

		sendTime := time.Now()
		var keySuffix string
		if order.Type == "CANCEL" {
			keySuffix = "_cancel"
		} else {
			keySuffix = "_active"
		}

		sentTimes.Store(order.OrderID+keySuffix, order)
		sentTimes.Store(order.OrderID+keySuffix+"_time", sendTime)
		activeSends.Add(1)

		orderBytes, err := json.Marshal(order)
		if err != nil {
			logger.Error("Failed to marshal order", "order_id", order.OrderID, "error", err)
			sentTimes.Delete(order.OrderID + keySuffix)
			sentTimes.Delete(order.OrderID + keySuffix + "_time")
			activeSends.Done()
			continue
		}

		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		err = conn.WriteMessage(websocket.TextMessage, orderBytes)
		if err != nil {
			logger.Error("WS write error", "worker_id", workerID, "order_id", order.OrderID, "error", err)
			sentTimes.Delete(order.OrderID + keySuffix)
			sentTimes.Delete(order.OrderID + keySuffix + "_time")
			activeSends.Done()

			// Record error telemetry
			telemetryChan <- TelemetryEvent{
				OrderID:      order.OrderID,
				MatchOrderID: "",
				Phase:        phase,
				Type:         order.Type,
				Side:         order.Side,
				Status:       "REJECTED",
				Price:        0,
				Qty:          0,
				Latency:      0,
				Timestamp:    time.Now(),
				Error:        err.Error(),
			}
			return
		}
	}

	// Wait up to 10 seconds for all pending responses to arrive
	doneChan := make(chan struct{})
	go func() {
		activeSends.Wait()
		close(doneChan)
	}()

	select {
	case <-doneChan:
		logger.Info("Bot worker gracefully finished all pending responses", "worker_id", workerID)
	case <-time.After(10 * time.Second):
		logger.Info("Bot worker finished wait period. Some resting limit orders remain.", "worker_id", workerID)
		// We do not record timeout events here anymore. Resting orders simply stay on the book.
	}
}

func stringsHasSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}

// publishTelemetryBatch batches telemetry entries and writes them to Redis Stream telemetry.raw.
func publishTelemetryBatch(ctx context.Context, rdb *redis.Client, runID string, telemetryChan <-chan TelemetryEvent, logger *slog.Logger) {
	const maxBatchSize = 500
	const maxBatchWait = 25 * time.Millisecond

	var batch []TelemetryEvent
	ticker := time.NewTicker(maxBatchWait)
	defer ticker.Stop()

	flush := func() {
		if len(batch) == 0 {
			return
		}

		pipe := rdb.Pipeline()
		for _, event := range batch {				values := map[string]interface{}{
					"run_id":         runID,
					"order_id":       event.OrderID,
					"match_order_id": event.MatchOrderID,
					"phase":          event.Phase,
					"type":           event.Type,
					"side":           event.Side,
					"status":         event.Status,
					"price":          strconv.FormatFloat(event.Price, 'f', 4, 64),
					"quantity":       strconv.Itoa(event.Qty),
					"latency_ns":     strconv.FormatInt(event.Latency.Nanoseconds(), 10),
					"timestamp_ns":   strconv.FormatInt(event.Timestamp.UnixNano(), 10),
				}
			if event.Error != "" {
				values["error"] = event.Error
			}

			pipe.XAdd(ctx, &redis.XAddArgs{
				Stream: "telemetry.raw",
				Values: values,
			})
		}

		_, err := pipe.Exec(ctx)
		if err != nil {
			logger.Error("Failed to write telemetry batch to Redis", "error", err)
		}

		batch = batch[:0]
	}

	for {
		select {
		case <-ctx.Done():
			// Flush any remaining
			flush()
			return
		case event, ok := <-telemetryChan:
			if !ok {
				flush()
				return
			}
			batch = append(batch, event)
			if len(batch) >= maxBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}
