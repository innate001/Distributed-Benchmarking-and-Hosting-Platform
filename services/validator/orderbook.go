package validator

import (
	"sort"
	"time"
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
