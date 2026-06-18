package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	"math/rand"

	"github.com/gorilla/websocket"
)

type OrderRequest struct {
	OrderID    string  `json:"order_id"`
	Type       string  `json:"type"`
	Side       string  `json:"side"`
	Price      float64 `json:"price"`
	Quantity   int     `json:"quantity"`
	SequenceNo int     `json:"sequence_no"`
}

type OrderResponse struct {
	OrderID      string  `json:"order_id"`
	MatchOrderID string  `json:"match_order_id"`
	Status       string  `json:"status"`
	FillPrice    float64 `json:"fill_price"`
	FillQty      int     `json:"fill_qty"`
	TimestampNs  int64   `json:"timestamp_ns"`
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

func main() {
	port := flag.Int("port", 8080, "Port to run")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	logger.Info("Starting BUGGY engine", "port", *port)

	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"healthy"}`))
	})

	http.HandleFunc("/ws/orders", func(w http.ResponseWriter, r *http.Request) {
		wsConn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}

		for {
			mt, payload, err := wsConn.ReadMessage()
			if err != nil {
				break
			}
			if mt != websocket.TextMessage {
				continue
			}

			var req OrderRequest
			json.Unmarshal(payload, &req)

			// Randomly drop 10% of requests completely
			if rand.Float32() < 0.10 {
				continue
			}

			// Introduce random latency jitter (1ms - 50ms)
			time.Sleep(time.Duration(rand.Intn(50)) * time.Millisecond)

			// Return incorrect prices
			resp := OrderResponse{
				OrderID:     req.OrderID,
				Status:      "FILLED",
				FillPrice:   req.Price + 5.0, // Incorrect price
				FillQty:     req.Quantity,
				TimestampNs: time.Now().UnixNano(),
			}
			wsConn.WriteJSON(resp)
		}
		wsConn.Close()
	})

	server := &http.Server{Addr: fmt.Sprintf(":%d", *port)}

	go func() {
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
		<-sigChan
		server.Close()
	}()

	server.ListenAndServe()
}
