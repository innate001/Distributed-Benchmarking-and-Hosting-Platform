package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Order represents an order in the pre-generated trace.
type Order struct {
	OrderID    string  `json:"order_id"`
	Type       string  `json:"type"` // LIMIT, MARKET, CANCEL
	Side       string  `json:"side"` // BUY, SELL
	Price      float64 `json:"price"`
	Quantity   int     `json:"quantity"`
	SequenceNo int     `json:"sequence_no"`
}

func main() {
	seed := flag.Int64("seed", 42, "Seed value for deterministic generation")
	count := flag.Int("count", 50000, "Number of orders to generate")
	chunkSize := flag.Int("chunk-size", 5000, "Size of each chunk for Redis storage")
	traceName := flag.String("name", "standard", "Name of the trace profile")
	redisAddr := flag.String("redis", "localhost:6379", "Redis address")
	outputDir := flag.String("out", "docs/load-profiles", "Directory to write trace JSON file")
	flag.Parse()

	fmt.Printf("Generating deterministic order trace...\n")
	fmt.Printf("  Name: %s\n", *traceName)
	fmt.Printf("  Seed: %d\n", *seed)
	fmt.Printf("  Count: %d\n", *count)
	fmt.Printf("  Chunk Size: %d\n", *chunkSize)

	// Seed the random source
	rng := rand.New(rand.NewSource(*seed))

	// Pre-allocate orders slice
	orders := make([]Order, 0, *count)

	// Keep track of active limit orders to target with cancels
	var activeOrderIDs []string

	for i := 0; i < *count; i++ {
		orderID := fmt.Sprintf("ord_%s_%06d", *traceName, i)

		// Decide order type based on weights: 50% LIMIT, 35% MARKET, 15% CANCEL
		rType := rng.Float64()
		var oType string
		if rType < 0.50 {
			oType = "LIMIT"
		} else if rType < 0.85 {
			oType = "MARKET"
		} else {
			oType = "CANCEL"
		}

		// Fallback CANCEL to LIMIT if no active orders to cancel
		if oType == "CANCEL" && len(activeOrderIDs) == 0 {
			oType = "LIMIT"
		}

		var side string
		if rng.Float64() < 0.50 {
			side = "BUY"
		} else {
			side = "SELL"
		}

		var price float64
		var qty int

		if oType == "LIMIT" || oType == "MARKET" {
			// Gaussian price around $100, standard deviation $2
			rawPrice := 100.0 + rng.NormFloat64()*2.0
			// Round to 2 decimal places
			price = math.Round(rawPrice*100.0) / 100.0

			// Log-uniform quantity between 1 and 1000
			rawQty := math.Exp(rng.Float64() * math.Log(1000.0))
			qty = int(math.Round(rawQty))
			if qty < 1 {
				qty = 1
			} else if qty > 1000 {
				qty = 1000
			}
		}

		if oType == "LIMIT" {
			activeOrderIDs = append(activeOrderIDs, orderID)
		} else if oType == "CANCEL" {
			// Select a random active order to cancel
			idx := rng.Intn(len(activeOrderIDs))
			targetOrderID := activeOrderIDs[idx]
			// Remove from active list
			activeOrderIDs[idx] = activeOrderIDs[len(activeOrderIDs)-1]
			activeOrderIDs = activeOrderIDs[:len(activeOrderIDs)-1]

			orderID = targetOrderID // Use the target order ID to cancel it
			price = 0.0
			qty = 0
		}

		orders = append(orders, Order{
			OrderID:    orderID,
			Type:       oType,
			Side:       side,
			Price:      price,
			Quantity:   qty,
			SequenceNo: i,
		})
	}

	// 1. Write trace to JSON file
	if err := os.MkdirAll(*outputDir, 0755); err != nil {
		fmt.Printf("Error creating output directory: %v\n", err)
		os.Exit(1)
	}

	fileName := filepath.Join(*outputDir, fmt.Sprintf("%s.json", *traceName))
	file, err := os.Create(fileName)
	if err != nil {
		fmt.Printf("Error creating output file: %v\n", err)
		os.Exit(1)
	}
	defer file.Close()

	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(orders); err != nil {
		fmt.Printf("Error encoding orders: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("✔ Trace saved to JSON file: %s\n", fileName)

	// 2. Connect to Redis and store partitioned chunks
	fmt.Printf("Connecting to Redis at %s to upload chunks...\n", *redisAddr)
	rdb := redis.NewClient(&redis.Options{
		Addr: *redisAddr,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Check connection
	if err := rdb.Ping(ctx).Err(); err != nil {
		fmt.Printf("Warning: Could not connect to Redis: %v\n", err)
		fmt.Printf("Trace generated offline, but skipping Redis storage. Running docker setup.bat will be needed.\n")
		return
	}

	// Clear previous trace lists if any
	keys, err := rdb.Keys(ctx, fmt.Sprintf("trace:%s:*", *traceName)).Result()
	if err == nil && len(keys) > 0 {
		rdb.Del(ctx, keys...)
		fmt.Printf("  Cleaned up %d old trace chunk keys\n", len(keys))
	}

	pipe := rdb.Pipeline()
	chunkIdx := 0
	var currentChunk []interface{}

	for idx, order := range orders {
		orderJSON, err := json.Marshal(order)
		if err != nil {
			fmt.Printf("Error marshaling order: %v\n", err)
			os.Exit(1)
		}
		currentChunk = append(currentChunk, string(orderJSON))

		// If chunk is full or this is the last order
		if len(currentChunk) == *chunkSize || idx == len(orders)-1 {
			listKey := fmt.Sprintf("trace:%s:chunk_%d", *traceName, chunkIdx)
			pipe.RPush(ctx, listKey, currentChunk...)
			chunkIdx++
			currentChunk = nil
		}
	}

	_, err = pipe.Exec(ctx)
	if err != nil {
		fmt.Printf("Error writing to Redis pipeline: %v\n", err)
		os.Exit(1)
	}

	// Store trace metadata in Redis
	metaKey := fmt.Sprintf("trace:%s:metadata", *traceName)
	err = rdb.HSet(ctx, metaKey, map[string]string{
		"name":       *traceName,
		"seed":       strconv.FormatInt(*seed, 10),
		"count":      strconv.Itoa(*count),
		"chunks":     strconv.Itoa(chunkIdx),
		"chunk_size": strconv.Itoa(*chunkSize),
	}).Err()
	if err != nil {
		fmt.Printf("Error writing trace metadata to Redis: %v\n", err)
	}

	fmt.Printf("✔ Deterministic trace loaded into Redis successfully! Total Chunks: %d\n", chunkIdx)
}
