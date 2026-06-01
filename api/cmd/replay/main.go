// Historical replay tool.
//
// Reads recorded trades from Postgres (executions table via persist.Reader,
// or a CSV file: ts_ns,symbol,side,type,price,quantity) and replays them as
// orders against the running API at a configurable speed multiplier.
//
// Examples:
//
//	go run ./cmd/replay -src pg -symbol BTC-USD -speed 10 -api http://localhost:8080
//	go run ./cmd/replay -src csv -file ticks.csv -speed 1
package main

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/example/order-matching-engine/api/internal/logj"
	"github.com/example/order-matching-engine/api/internal/persist"
)

type tick struct {
	tsNs   int64
	symbol string
	side   string
	otype  string
	price  float64
	qty    uint64
}

func main() {
	src := flag.String("src", "pg", "tick source: pg | csv")
	dsn := flag.String("dsn", os.Getenv("POSTGRES_DSN"), "postgres DSN (for src=pg)")
	file := flag.String("file", "", "CSV file (for src=csv): ts_ns,symbol,side,type,price,quantity")
	symbol := flag.String("symbol", "BTC-USD", "symbol to replay")
	limit := flag.Int("limit", 1000, "max ticks to load (pg)")
	apiURL := flag.String("api", "http://localhost:8080", "API base URL")
	speed := flag.Float64("speed", 1.0, "replay speed multiplier (>1 = faster than real-time)")
	flag.Parse()

	logj.SetService("replay")

	ticks, err := loadTicks(*src, *dsn, *file, *symbol, *limit)
	if err != nil {
		logj.Error("load.failed", logj.F("err", err.Error()))
		os.Exit(1)
	}
	if len(ticks) == 0 {
		logj.Warn("no.ticks", nil)
		return
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i].tsNs < ticks[j].tsNs })
	logj.Info("replay.start", logj.F("ticks", len(ticks), "speed", *speed, "api", *apiURL))

	t0 := ticks[0].tsNs
	wallStart := time.Now()
	client := &http.Client{Timeout: 5 * time.Second}
	sent, failed := 0, 0
	for _, tk := range ticks {
		// Schedule against the wall clock, scaled by speed.
		dt := time.Duration(float64(tk.tsNs-t0) / *speed)
		target := wallStart.Add(dt)
		if d := time.Until(target); d > 0 {
			time.Sleep(d)
		}
		body, _ := json.Marshal(map[string]any{
			"account":  "replay",
			"symbol":   tk.symbol,
			"side":     tk.side,
			"type":     tk.otype,
			"price":    tk.price,
			"quantity": tk.qty,
		})
		resp, err := client.Post(*apiURL+"/order", "application/json", bytes.NewReader(body))
		if err != nil {
			failed++
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			failed++
		} else {
			sent++
		}
	}
	logj.Info("replay.done", logj.F("sent", sent, "failed", failed,
		"elapsed_ms", time.Since(wallStart).Milliseconds()))
}

func loadTicks(src, dsn, file, symbol string, limit int) ([]tick, error) {
	switch src {
	case "pg":
		if dsn == "" {
			return nil, fmt.Errorf("pg source requires -dsn or POSTGRES_DSN")
		}
		r := persist.NewReader(dsn)
		rows, err := r.RecentTrades(symbol, limit)
		if err != nil {
			return nil, err
		}
		out := make([]tick, 0, len(rows))
		// Postgres trades have wall-clock timestamps as strings; rather than
		// parse them, synthesise a monotonic 10ms spacing — the -speed flag
		// then meaningfully scales replay rate.
		base := int64(0)
		const stepNs = 10_000_000 // 10ms
		for _, t := range rows {
			out = append(out,
				tick{tsNs: base, symbol: t.Symbol, side: "SELL", otype: "LIMIT", price: t.Price, qty: t.Quantity},
				tick{tsNs: base + 1, symbol: t.Symbol, side: "BUY", otype: "LIMIT", price: t.Price, qty: t.Quantity},
			)
			base += stepNs
		}
		return out, nil
	case "csv":
		if file == "" {
			return nil, fmt.Errorf("csv source requires -file")
		}
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		rd := csv.NewReader(bufio.NewReader(f))
		rd.FieldsPerRecord = -1
		var out []tick
		first := true
		for {
			rec, err := rd.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			if first {
				first = false
				if _, err := strconv.ParseInt(rec[0], 10, 64); err != nil {
					continue // header line
				}
			}
			if len(rec) < 6 {
				continue
			}
			ts, _ := strconv.ParseInt(rec[0], 10, 64)
			price, _ := strconv.ParseFloat(rec[4], 64)
			qty, _ := strconv.ParseUint(rec[5], 10, 64)
			out = append(out, tick{tsNs: ts, symbol: rec[1], side: rec[2], otype: rec[3], price: price, qty: qty})
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unknown source: %s", src)
	}
}
