package main

import (
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	_ "github.com/lib/pq"
	"validator"
)

// TraceOrder represents the JSON trace format (which has float price).
type TraceOrder struct {
	OrderID    string  `json:"order_id"`
	Type       string  `json:"type"`
	Side       string  `json:"side"`
	Price      float64 `json:"price"`
	Quantity   int     `json:"quantity"`
	SequenceNo int     `json:"sequence_no"`
}

// FillRecord stores an expected fill with the originating order's sequence number.
type FillRecord struct {
	OrderID      string
	MatchOrderID string
	Price        int64
	Qty          int
	SequenceNo   int
}

func main() {
	traceName := flag.String("trace", "standard", "Name of the trace profile")
	traceDir := flag.String("trace-dir", "docs/load-profiles", "Directory containing trace files")
	dbConn := flag.String("db", "postgres://iicpc:iicpc_secret@iicpc-postgres:5432/iicpc?sslmode=disable", "PostgreSQL database DSN")
	flag.Parse()

	fmt.Printf("Starting pre-compute pipeline...\n")
	fmt.Printf("  Trace: %s\n", *traceName)

	// 1. Read the trace file
	tracePath := filepath.Join(*traceDir, fmt.Sprintf("%s.json", *traceName))
	fileBytes, err := os.ReadFile(tracePath)
	if err != nil {
		fmt.Printf("Error reading trace file: %v\n", err)
		os.Exit(1)
	}

	var traceOrders []TraceOrder
	if err := json.Unmarshal(fileBytes, &traceOrders); err != nil {
		fmt.Printf("Error parsing trace JSON: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("✔ Loaded %d trace orders successfully\n", len(traceOrders))

	// 2. Replay orders in the reference matching engine
	ob := validator.NewOrderBook()
	var fillRecords []FillRecord

	fmt.Printf("Replaying trace through the reference orderbook...\n")
	for _, to := range traceOrders {
		if to.Type == "CANCEL" {
			ob.CancelOrder(to.OrderID)
		} else {
			// Convert float price to int64 fixed-point (price * 10000)
			fixedPrice := int64(math.Round(to.Price * 10000.0))
			order := &validator.Order{
				OrderID:  to.OrderID,
				Side:     to.Side,
				Type:     to.Type,
				Price:    fixedPrice,
				Quantity: to.Quantity,
			}
			fills := ob.ProcessOrder(order)
			for _, f := range fills {
				fillRecords = append(fillRecords, FillRecord{
					OrderID:      f.OrderID,
					MatchOrderID: f.MatchOrderID,
					Price:        f.Price,
					Qty:          f.Quantity,
					SequenceNo:   to.SequenceNo,
				})
			}
		}
	}
	fmt.Printf("✔ Replay complete. Generated %d expected fill events\n", len(fillRecords))

	// 3. Connect to PostgreSQL
	fmt.Printf("Connecting to PostgreSQL at DSN...\n")
	db, err := sql.Open("postgres", *dbConn)
	if err != nil {
		fmt.Printf("Error opening DB connection: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()

	// Wait up to 10 seconds for DB connection to be verified
	var dbErr error
	for i := 0; i < 5; i++ {
		dbErr = db.Ping()
		if dbErr == nil {
			break
		}
		time.Sleep(1 * time.Second)
	}
	if dbErr != nil {
		fmt.Printf("Error pinging database: %v\n", dbErr)
		os.Exit(1)
	}

	// 4. Store expected fills in PostgreSQL
	tx, err := db.Begin()
	if err != nil {
		fmt.Printf("Error starting database transaction: %v\n", err)
		os.Exit(1)
	}

	// Clean up old expected fills for this trace
	_, err = tx.Exec("DELETE FROM expected_fills WHERE trace_id = $1", *traceName)
	if err != nil {
		tx.Rollback()
		fmt.Printf("Error cleaning up old fills: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Inserting expected fills into PostgreSQL...\n")
	stmt, err := tx.Prepare(`
		INSERT INTO expected_fills (trace_id, order_index, order_id, match_order_id, expected_price, expected_qty, order_sequence_no)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`)
	if err != nil {
		tx.Rollback()
		fmt.Printf("Error preparing insert statement: %v\n", err)
		os.Exit(1)
	}
	defer stmt.Close()

	for idx, fr := range fillRecords {
		_, err = stmt.Exec(*traceName, idx, fr.OrderID, fr.MatchOrderID, fr.Price, fr.Qty, fr.SequenceNo)
		if err != nil {
			tx.Rollback()
			fmt.Printf("Error inserting fill at index %d: %v\n", idx, err)
			os.Exit(1)
		}
	}

	if err := tx.Commit(); err != nil {
		fmt.Printf("Error committing transaction: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("✔ Pre-computation complete! Successfully stored %d expected fills in PostgreSQL\n", len(fillRecords))
}
