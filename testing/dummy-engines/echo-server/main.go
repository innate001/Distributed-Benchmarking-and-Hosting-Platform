package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// Order represents an order processed by the reference matching engine.
type Order struct {
	OrderID   string `json:"order_id"`
	Side      string `json:"side"` // BUY, SELL
	Type      string `json:"type"` // LIMIT, MARKET
	Price     int64  `json:"price"` // Fixed-point (Price * 10000)
	Quantity  int    `json:"quantity"`
	OriginalQ int    `json:"original_q"`
}

// Fill represents a transaction fill event.
type Fill struct {
	OrderID      string `json:"order_id"`
	MatchOrderID string `json:"match_order_id"`
	Side         string `json:"side"` // BUY or SELL of the incoming order
	Price        int64  `json:"price"`
	Quantity     int    `json:"quantity"`
	TimestampNs  int64  `json:"timestamp_ns"`
}

// PriceLevel represents a group of orders resting at the same price.
type PriceLevel struct {
	Price  int64
	Orders []*Order
}

// OrderLocation tracks where an order rests in the book.
type OrderLocation struct {
	Price int64
	Side  string
	Index int
}

// OrderBook represents the reference L2 limit orderbook matching engine.
type OrderBook struct {
	Bids       []*PriceLevel // Sorted DESCENDING (highest price first)
	Asks       []*PriceLevel // Sorted ASCENDING (lowest price first)
	OrderIndex map[string]*OrderLocation
}

// NewOrderBook instantiates a new empty orderbook.
func NewOrderBook() *OrderBook {
	return &OrderBook{
		Bids:       make([]*PriceLevel, 0),
		Asks:       make([]*PriceLevel, 0),
		OrderIndex: make(map[string]*OrderLocation),
	}
}

// ProcessOrder matches an incoming order against resting liquidity.
func (ob *OrderBook) ProcessOrder(incoming *Order) []Fill {
	incoming.OriginalQ = incoming.Quantity
	var fills []Fill

	if incoming.Type == "MARKET" {
		return ob.processMarketOrder(incoming)
	}

	// LIMIT Order Matching
	if incoming.Side == "BUY" {
		// Match against asks
		for len(ob.Asks) > 0 && incoming.Quantity > 0 {
			bestAskLevel := ob.Asks[0]
			// Limit price must cross ask price
			if incoming.Price < bestAskLevel.Price {
				break
			}

			// Match with orders at this price level
			for len(bestAskLevel.Orders) > 0 && incoming.Quantity > 0 {
				askOrder := bestAskLevel.Orders[0]
				matchQty := incoming.Quantity
				if askOrder.Quantity < matchQty {
					matchQty = askOrder.Quantity
				}

				// Create fill (matched at RESTING ask price, per financial rules)
				fillTime := time.Now().UnixNano()
				fills = append(fills, Fill{
					OrderID:      incoming.OrderID,
					MatchOrderID: askOrder.OrderID,
					Side:         "BUY",
					Price:        bestAskLevel.Price,
					Quantity:     matchQty,
					TimestampNs:  fillTime,
				})

				incoming.Quantity -= matchQty
				askOrder.Quantity -= matchQty

				if askOrder.Quantity == 0 {
					// Remove fully filled ask order
					bestAskLevel.Orders = bestAskLevel.Orders[1:]
				}
			}

			if len(bestAskLevel.Orders) == 0 {
				// Remove empty price level
				ob.Asks = ob.Asks[1:]
			}
		}

		// If there is still quantity remaining, it rests on the bid side
		if incoming.Quantity > 0 {
			ob.addLimitOrder(incoming)
		} else {
			ob.IndexBook()
		}

	} else { // SELL Order
		// Match against bids
		for len(ob.Bids) > 0 && incoming.Quantity > 0 {
			bestBidLevel := ob.Bids[0]
			// Limit price must cross bid price
			if incoming.Price > bestBidLevel.Price {
				break
			}

			// Match with orders at this price level
			for len(bestBidLevel.Orders) > 0 && incoming.Quantity > 0 {
				bidOrder := bestBidLevel.Orders[0]
				matchQty := incoming.Quantity
				if bidOrder.Quantity < matchQty {
					matchQty = bidOrder.Quantity
				}

				// Create fill (matched at RESTING bid price)
				fillTime := time.Now().UnixNano()
				fills = append(fills, Fill{
					OrderID:      incoming.OrderID,
					MatchOrderID: bidOrder.OrderID,
					Side:         "SELL",
					Price:        bestBidLevel.Price,
					Quantity:     matchQty,
					TimestampNs:  fillTime,
				})

				incoming.Quantity -= matchQty
				bidOrder.Quantity -= matchQty

				if bidOrder.Quantity == 0 {
					// Remove fully filled bid order
					bestBidLevel.Orders = bestBidLevel.Orders[1:]
				}
			}

			if len(bestBidLevel.Orders) == 0 {
				// Remove empty price level
				ob.Bids = ob.Bids[1:]
			}
		}

		// If there is still quantity remaining, it rests on the ask side
		if incoming.Quantity > 0 {
			ob.addLimitOrder(incoming)
		} else {
			ob.IndexBook()
		}
	}

	return fills
}

// processMarketOrder executes a market order immediately sweeping available levels.
func (ob *OrderBook) processMarketOrder(incoming *Order) []Fill {
	var fills []Fill

	if incoming.Side == "BUY" {
		for len(ob.Asks) > 0 && incoming.Quantity > 0 {
			bestAskLevel := ob.Asks[0]
			for len(bestAskLevel.Orders) > 0 && incoming.Quantity > 0 {
				askOrder := bestAskLevel.Orders[0]
				matchQty := incoming.Quantity
				if askOrder.Quantity < matchQty {
					matchQty = askOrder.Quantity
				}

				fills = append(fills, Fill{
					OrderID:      incoming.OrderID,
					MatchOrderID: askOrder.OrderID,
					Side:         "BUY",
					Price:        bestAskLevel.Price,
					Quantity:     matchQty,
					TimestampNs:  time.Now().UnixNano(),
				})

				incoming.Quantity -= matchQty
				askOrder.Quantity -= matchQty

				if askOrder.Quantity == 0 {
					bestAskLevel.Orders = bestAskLevel.Orders[1:]
				}
			}

			if len(bestAskLevel.Orders) == 0 {
				ob.Asks = ob.Asks[1:]
			}
		}
	} else { // SELL
		for len(ob.Bids) > 0 && incoming.Quantity > 0 {
			bestBidLevel := ob.Bids[0]
			for len(bestBidLevel.Orders) > 0 && incoming.Quantity > 0 {
				bidOrder := bestBidLevel.Orders[0]
				matchQty := incoming.Quantity
				if bidOrder.Quantity < matchQty {
					matchQty = bidOrder.Quantity
				}

				fills = append(fills, Fill{
					OrderID:      incoming.OrderID,
					MatchOrderID: bidOrder.OrderID,
					Side:         "SELL",
					Price:        bestBidLevel.Price,
					Quantity:     matchQty,
					TimestampNs:  time.Now().UnixNano(),
				})

				incoming.Quantity -= matchQty
				bidOrder.Quantity -= matchQty

				if bidOrder.Quantity == 0 {
					bestBidLevel.Orders = bestBidLevel.Orders[1:]
				}
			}

			if len(bestBidLevel.Orders) == 0 {
				ob.Bids = ob.Bids[1:]
			}
		}
	}

	// Rebuild index after sweeps
	ob.IndexBook()
	return fills
}

// CancelOrder removes an active order from the book by ID.
func (ob *OrderBook) CancelOrder(orderID string) bool {
	loc, found := ob.OrderIndex[orderID]
	if !found {
		return false
	}

	if loc.Side == "BUY" {
		// Find price level
		idx := sort.Search(len(ob.Bids), func(i int) bool {
			return ob.Bids[i].Price <= loc.Price
		})
		if idx < len(ob.Bids) && ob.Bids[idx].Price == loc.Price {
			level := ob.Bids[idx]
			// Remove from slice at loc.Index
			level.Orders = append(level.Orders[:loc.Index], level.Orders[loc.Index+1:]...)
			if len(level.Orders) == 0 {
				// Remove empty price level
				ob.Bids = append(ob.Bids[:idx], ob.Bids[idx+1:]...)
			}
		}
	} else {
		// Find price level
		idx := sort.Search(len(ob.Asks), func(i int) bool {
			return ob.Asks[i].Price >= loc.Price
		})
		if idx < len(ob.Asks) && ob.Asks[idx].Price == loc.Price {
			level := ob.Asks[idx]
			// Remove from slice at loc.Index
			level.Orders = append(level.Orders[:loc.Index], level.Orders[loc.Index+1:]...)
			if len(level.Orders) == 0 {
				// Remove empty price level
				ob.Asks = append(ob.Asks[:idx], ob.Asks[idx+1:]...)
			}
		}
	}

	ob.IndexBook()
	return true
}

// addLimitOrder adds a limit order to the appropriate sorted price level.
func (ob *OrderBook) addLimitOrder(order *Order) {
	if order.Side == "BUY" {
		// Find price level or insert one (descending order for bids)
		idx := sort.Search(len(ob.Bids), func(i int) bool {
			return ob.Bids[i].Price <= order.Price
		})
		if idx < len(ob.Bids) && ob.Bids[idx].Price == order.Price {
			ob.Bids[idx].Orders = append(ob.Bids[idx].Orders, order)
		} else {
			// Insert new level at idx
			newLevel := &PriceLevel{Price: order.Price, Orders: []*Order{order}}
			ob.Bids = append(ob.Bids, nil)
			copy(ob.Bids[idx+1:], ob.Bids[idx:])
			ob.Bids[idx] = newLevel
		}
	} else {
		// Find price level or insert one (ascending order for asks)
		idx := sort.Search(len(ob.Asks), func(i int) bool {
			return ob.Asks[i].Price >= order.Price
		})
		if idx < len(ob.Asks) && ob.Asks[idx].Price == order.Price {
			ob.Asks[idx].Orders = append(ob.Asks[idx].Orders, order)
		} else {
			// Insert new level at idx
			newLevel := &PriceLevel{Price: order.Price, Orders: []*Order{order}}
			ob.Asks = append(ob.Asks, nil)
			copy(ob.Asks[idx+1:], ob.Asks[idx:])
			ob.Asks[idx] = newLevel
		}
	}
	ob.IndexBook()
}

// IndexBook rebuilds the OrderIndex mapping.
func (ob *OrderBook) IndexBook() {
	ob.OrderIndex = make(map[string]*OrderLocation)
	for _, level := range ob.Bids {
		for i, order := range level.Orders {
			ob.OrderIndex[order.OrderID] = &OrderLocation{
				Price: level.Price,
				Side:  "BUY",
				Index: i,
			}
		}
	}
	for _, level := range ob.Asks {
		for i, order := range level.Orders {
			ob.OrderIndex[order.OrderID] = &OrderLocation{
				Price: level.Price,
				Side:  "SELL",
				Index: i,
			}
		}
	}
}

// ---------------------------------------------------------
// WebSocket and Server Logic
// ---------------------------------------------------------

// OrderRequest represents the incoming order payload from a contestant or load generator.
type OrderRequest struct {
	OrderID    string  `json:"order_id"`
	Type       string  `json:"type"`     // LIMIT, MARKET, CANCEL
	Side       string  `json:"side"`     // BUY, SELL
	Price      float64 `json:"price"`    // External float representation
	Quantity   int     `json:"quantity"`
	SequenceNo int     `json:"sequence_no"`
}

// OrderResponse represents the execution report / fill report returned to the sender.
type OrderResponse struct {
	OrderID      string  `json:"order_id"`
	MatchOrderID string  `json:"match_order_id"`
	Status       string  `json:"status"` // FILLED, CANCELLED, REJECTED
	FillPrice    float64 `json:"fill_price"`
	FillQty      int     `json:"fill_qty"`
	TimestampNs  int64   `json:"timestamp_ns"`
}

type ClientConnection struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (c *ClientConnection) WriteJSON(v interface{}) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn.WriteJSON(v)
}

// Global registry of OrderID -> ClientConnection
var (
	clientRegistryMu sync.RWMutex
	clientRegistry   = make(map[string]*ClientConnection)
)

func registerOrderOwner(orderID string, c *ClientConnection) {
	clientRegistryMu.Lock()
	defer clientRegistryMu.Unlock()
	clientRegistry[orderID] = c
}

func getOrderOwner(orderID string) *ClientConnection {
	clientRegistryMu.RLock()
	defer clientRegistryMu.RUnlock()
	return clientRegistry[orderID]
}

// SequencedOrder wraps an incoming request with its origin connection.
type SequencedOrder struct {
	Req  OrderRequest
	Conn *ClientConnection
}

// Sequencer buffers out-of-order messages and processes them strictly by SequenceNo.
type Sequencer struct {
	mu        sync.Mutex
	cond      *sync.Cond
	nextSeq   int
	buffer    map[int]SequencedOrder
	orderBook *OrderBook
	logger    *slog.Logger
}

func NewSequencer(logger *slog.Logger) *Sequencer {
	s := &Sequencer{
		nextSeq:   0,
		buffer:    make(map[int]SequencedOrder),
		orderBook: NewOrderBook(),
		logger:    logger,
	}
	s.cond = sync.NewCond(&s.mu)
	return s
}

func (s *Sequencer) Start() {
	go func() {
		for {
			s.mu.Lock()
			for {
				if _, ok := s.buffer[s.nextSeq]; ok {
					break
				}
				s.cond.Wait()
			}
			seqOrder := s.buffer[s.nextSeq]
			delete(s.buffer, s.nextSeq)
			s.nextSeq++
			s.mu.Unlock()

			s.processOrder(seqOrder)
		}
	}()
}

func (s *Sequencer) Enqueue(order SequencedOrder) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// If a new test phase starts, the load generator sends the trace from the beginning.
	// We detect this by receiving sequence 0 when we were expecting a much higher number.
	if order.Req.SequenceNo == 0 && s.nextSeq > 0 {
		s.logger.Info("New load test phase detected (seq 0), resetting sequencer state")
		s.nextSeq = 0
		s.orderBook = NewOrderBook()
		// Clean up any lingering old connections in the registry to avoid leaks
		clientRegistryMu.Lock()
		clientRegistry = make(map[string]*ClientConnection)
		clientRegistryMu.Unlock()
	}

	s.buffer[order.Req.SequenceNo] = order
	s.cond.Signal()
}

func (s *Sequencer) processOrder(seqOrder SequencedOrder) {
	req := seqOrder.Req
	
	// Register the owner so Maker fills can be sent later
	if req.Type != "CANCEL" {
		registerOrderOwner(req.OrderID, seqOrder.Conn)
	}

	if req.Type == "CANCEL" {
		success := s.orderBook.CancelOrder(req.OrderID)
		status := "REJECTED"
		if success {
			status = "CANCELLED"
		}
		
		resp := OrderResponse{
			OrderID:      req.OrderID,
			MatchOrderID: "",
			Status:       status,
			FillPrice:    0.0,
			FillQty:      0,
			TimestampNs:  time.Now().UnixNano(),
		}
		seqOrder.Conn.WriteJSON(resp)
		return
	}

	fixedPrice := int64(math.Round(req.Price * 10000.0))
	internalOrder := &Order{
		OrderID:   req.OrderID,
		Side:      req.Side,
		Type:      req.Type,
		Price:     fixedPrice,
		Quantity:  req.Quantity,
		OriginalQ: req.Quantity,
	}

	fills := s.orderBook.ProcessOrder(internalOrder)

	if len(fills) == 0 {
		// Resting limit order. 
		// Stay silent so the order remains in load-generator's waitlist for future maker fills.
		return
	}

	// Order had fills. Generate responses for Taker and Maker
	for _, fill := range fills {
		fillPriceFloat := float64(fill.Price) / 10000.0

		// 1. Response for Taker (the incoming order)
		respTaker := OrderResponse{
			OrderID:      fill.OrderID,
			MatchOrderID: fill.MatchOrderID,
			Status:       "FILLED",
			FillPrice:    fillPriceFloat,
			FillQty:      fill.Quantity,
			TimestampNs:  fill.TimestampNs,
		}
		seqOrder.Conn.WriteJSON(respTaker)

		// 2. Response for Maker (the resting order)
		makerConn := getOrderOwner(fill.MatchOrderID)
		if makerConn != nil {
			respMaker := OrderResponse{
				OrderID:      fill.MatchOrderID,
				MatchOrderID: fill.OrderID,
				Status:       "FILLED",
				FillPrice:    fillPriceFloat,
				FillQty:      fill.Quantity,
				TimestampNs:  fill.TimestampNs,
			}
			makerConn.WriteJSON(respMaker)
		} else {
			s.logger.Warn("Maker connection not found in registry", "maker_order_id", fill.MatchOrderID)
		}
	}
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool { return true },
}

func main() {
	port := flag.Int("port", 8080, "Port to run the echo server on")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	logger.Info("Starting sequenced dummy echo server", "port", *port)

	sequencer := NewSequencer(logger)
	sequencer.Start()
	logger.Info("Sequencer engine started")

	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"healthy"}`))
	})

	http.HandleFunc("/ws/orders", func(w http.ResponseWriter, r *http.Request) {
		wsConn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			logger.Error("Failed to upgrade websocket connection", "error", err)
			return
		}
		
		clientConn := &ClientConnection{conn: wsConn}
		
		logger.Info("New load testing client connected")

		for {
			messageType, payload, err := wsConn.ReadMessage()
			if err != nil {
				if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
					logger.Error("Websocket read error", "error", err)
				}
				break
			}

			if messageType != websocket.TextMessage {
				continue
			}

			var req OrderRequest
			if err := json.Unmarshal(payload, &req); err != nil {
				logger.Warn("Failed to decode WS order", "error", err)
				continue
			}

			// Enqueue into sequencer for strictly ordered processing
			sequencer.Enqueue(SequencedOrder{
				Req:  req,
				Conn: clientConn,
			})
		}
		
		wsConn.Close()
		logger.Info("Client disconnected")
	})

	server := &http.Server{
		Addr: fmt.Sprintf(":%d", *port),
		// No ReadTimeout/WriteTimeout — WebSocket connections are long-lived.
		// HTTP-level timeouts forcibly close the underlying TCP connection which
		// causes broken pipe errors for all concurrent bots under load.
	}

	go func() {
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
		<-sigChan

		logger.Info("Shutting down echo server...")
		_ = server.Close()
	}()

	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		logger.Error("Server failed", "error", err)
		os.Exit(1)
	}

	logger.Info("Server stopped cleanly")
}
