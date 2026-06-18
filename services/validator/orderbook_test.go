package validator

import (
	"testing"
)

// TestCrossingLimits verifies that crossing limit orders fill at the resting order's price.
func TestCrossingLimits(t *testing.T) {
	ob := NewOrderBook()

	// 1. Place resting BUY order at $50.00 (500000 ticks)
	buyOrder := &Order{
		OrderID:  "buy_1",
		Side:     "BUY",
		Type:     "LIMIT",
		Price:    500000,
		Quantity: 100,
	}
	fills := ob.ProcessOrder(buyOrder)
	if len(fills) != 0 {
		t.Fatalf("Resting BUY order should not fill immediately, got %d fills", len(fills))
	}

	// 2. Incoming SELL order at $49.00 (490000 ticks) crosses the resting BUY
	sellOrder := &Order{
		OrderID:  "sell_1",
		Side:     "SELL",
		Type:     "LIMIT",
		Price:    490000,
		Quantity: 80,
	}
	fills = ob.ProcessOrder(sellOrder)
	if len(fills) != 1 {
		t.Fatalf("Expected 1 fill, got %d", len(fills))
	}

	fill := fills[0]
	if fill.Price != 500000 {
		t.Errorf("Expected fill price to be resting price $50.00 (500000), got %d", fill.Price)
	}
	if fill.Quantity != 80 {
		t.Errorf("Expected fill quantity to be 80, got %d", fill.Quantity)
	}
}

// TestMarketSweeps verifies that market orders sweep multiple price levels in order.
func TestMarketSweeps(t *testing.T) {
	ob := NewOrderBook()

	// Place three resting SELL orders at different price levels
	ob.ProcessOrder(&Order{OrderID: "sell_1", Side: "SELL", Type: "LIMIT", Price: 490000, Quantity: 100})
	ob.ProcessOrder(&Order{OrderID: "sell_2", Side: "SELL", Type: "LIMIT", Price: 500000, Quantity: 150})
	ob.ProcessOrder(&Order{OrderID: "sell_3", Side: "SELL", Type: "LIMIT", Price: 510000, Quantity: 200})

	// Incoming MARKET BUY order for 300 shares sweeps sell_1, sell_2, and part of sell_3
	marketBuy := &Order{
		OrderID:  "buy_market",
		Side:     "BUY",
		Type:     "MARKET",
		Quantity: 300,
	}
	fills := ob.ProcessOrder(marketBuy)

	if len(fills) != 3 {
		t.Fatalf("Expected 3 fills, got %d", len(fills))
	}

	// First fill: 100 @ 49.00 against sell_1
	if fills[0].Price != 490000 || fills[0].Quantity != 100 || fills[0].MatchOrderID != "sell_1" {
		t.Errorf("First fill mismatch: %+v", fills[0])
	}
	// Second fill: 150 @ 50.00 against sell_2
	if fills[1].Price != 500000 || fills[1].Quantity != 150 || fills[1].MatchOrderID != "sell_2" {
		t.Errorf("Second fill mismatch: %+v", fills[1])
	}
	// Third fill: 50 @ 51.00 against sell_3
	if fills[2].Price != 510000 || fills[2].Quantity != 50 || fills[2].MatchOrderID != "sell_3" {
		t.Errorf("Third fill mismatch: %+v", fills[2])
	}
}

// TestCancelThenMarket verifies that a cancelled order cannot be filled by an incoming market order.
func TestCancelThenMarket(t *testing.T) {
	ob := NewOrderBook()

	// 1. Place a limit sell order
	ob.ProcessOrder(&Order{OrderID: "sell_1", Side: "SELL", Type: "LIMIT", Price: 500000, Quantity: 100})

	// 2. Cancel the order
	cancelled := ob.CancelOrder("sell_1")
	if !cancelled {
		t.Fatalf("Expected cancellation to succeed")
	}

	// 3. Try to sweep it with a market buy
	marketBuy := &Order{
		OrderID:  "buy_market",
		Side:     "BUY",
		Type:     "MARKET",
		Quantity: 100,
	}
	fills := ob.ProcessOrder(marketBuy)
	if len(fills) != 0 {
		t.Errorf("Expected 0 fills, got %d fills: %+v", len(fills), fills)
	}
}

// TestEmptyBookMarket verifies that market orders against an empty book result in no fills.
func TestEmptyBookMarket(t *testing.T) {
	ob := NewOrderBook()

	marketBuy := &Order{
		OrderID:  "buy_market",
		Side:     "BUY",
		Type:     "MARKET",
		Quantity: 100,
	}
	fills := ob.ProcessOrder(marketBuy)
	if len(fills) != 0 {
		t.Errorf("Expected 0 fills on empty book, got %d", len(fills))
	}
}

// TestPartialFillRemainder verifies that partial fills leave correct resting remainders.
func TestPartialFillRemainder(t *testing.T) {
	ob := NewOrderBook()

	// Place resting BUY order for 100 @ 50.00
	ob.ProcessOrder(&Order{OrderID: "buy_1", Side: "BUY", Type: "LIMIT", Price: 500000, Quantity: 100})

	// Incoming SELL order for 30 @ 49.00 matches 30
	fills := ob.ProcessOrder(&Order{OrderID: "sell_1", Side: "SELL", Type: "LIMIT", Price: 490000, Quantity: 30})
	if len(fills) != 1 || fills[0].Quantity != 30 {
		t.Fatalf("Expected 1 fill of 30, got %+v", fills)
	}

	// Verify remainder of buy_1 is resting at 70 qty
	loc, found := ob.OrderIndex["buy_1"]
	if !found {
		t.Fatalf("Expected buy_1 to remain in index")
	}

	level := ob.Bids[0]
	if level.Price != 500000 {
		t.Errorf("Expected price level 500000, got %d", level.Price)
	}
	if level.Orders[loc.Index].Quantity != 70 {
		t.Errorf("Expected resting qty to be 70, got %d", level.Orders[loc.Index].Quantity)
	}
}

// TestFIFOQueuePriority verifies FIFO time priority at the same price level.
func TestFIFOQueuePriority(t *testing.T) {
	ob := NewOrderBook()

	// Place two resting buy orders at $50.00
	ob.ProcessOrder(&Order{OrderID: "buy_first", Side: "BUY", Type: "LIMIT", Price: 500000, Quantity: 100})
	ob.ProcessOrder(&Order{OrderID: "buy_second", Side: "BUY", Type: "LIMIT", Price: 500000, Quantity: 100})

	// Sell order for 120 qty should fully fill buy_first and partially fill buy_second
	fills := ob.ProcessOrder(&Order{OrderID: "sell_incoming", Side: "SELL", Type: "LIMIT", Price: 500000, Quantity: 120})

	if len(fills) != 2 {
		t.Fatalf("Expected 2 fills, got %d", len(fills))
	}

	if fills[0].MatchOrderID != "buy_first" || fills[0].Quantity != 100 {
		t.Errorf("First fill should match buy_first for 100, got: %+v", fills[0])
	}
	if fills[1].MatchOrderID != "buy_second" || fills[1].Quantity != 20 {
		t.Errorf("Second fill should match buy_second for 20, got: %+v", fills[1])
	}
}
