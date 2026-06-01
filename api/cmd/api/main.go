// REST gateway. Forwards order/cancel/snapshot to the C++ engine via the
// engineclient TCP protocol. Falls back gracefully if the engine isn't up
// so the binary still starts (useful for local API testing).
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/example/order-matching-engine/api/internal/engineclient"
	"github.com/example/order-matching-engine/api/internal/logj"
	"github.com/example/order-matching-engine/api/internal/persist"
	"github.com/example/order-matching-engine/api/internal/risk"
)

type placeReq struct {
	Account  string  `json:"account"`
	Symbol   string  `json:"symbol"`
	Side     string  `json:"side"`
	Type     string  `json:"type"`
	Price    float64 `json:"price"`
	Quantity uint64  `json:"quantity"`
}

type cancelReq struct {
	OrderID uint64 `json:"orderId"`
}

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	engineAddr := flag.String("engine", "127.0.0.1:9001", "engine command port")
	dsn := flag.String("dsn", os.Getenv("POSTGRES_DSN"), "postgres DSN (e.g. postgres://ome:ome@postgres:5432/ome)")
	flag.Parse()

	var ec *engineclient.Client
	for i := 0; i < 5; i++ {
		c, err := engineclient.Dial(*engineAddr)
		if err == nil {
			ec = c
			break
		}
		logj.Warn("engine.dial.retry", logj.F("attempt", i+1, "err", err.Error()))
		time.Sleep(time.Second)
	}
	if ec == nil {
		logj.Error("engine.unreachable", logj.F("addr", *engineAddr))
	}

	var pw *persist.Writer
	var pr *persist.Reader
	if *dsn != "" {
		pw = persist.NewWriter(*dsn, persist.Options{})
		go pw.Run()
		pr = persist.NewReader(*dsn)
		logj.Info("persist.start", logj.F("dsn", *dsn))
	} else {
		logj.Info("persist.disabled", nil)
	}

	risk := risk.New()

	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok"))
	})

	mux.HandleFunc("/order", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if ec == nil {
			http.Error(w, "engine unavailable", http.StatusServiceUnavailable)
			return
		}
		var p placeReq
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		acct := p.Account
		if acct == "" {
			acct = "default"
		}
		if err := risk.CheckAndReserve(acct, p.Side, p.Type, p.Price, p.Quantity, p.Price); err != nil {
			logj.Warn("risk.reject", logj.F("account", acct, "symbol", p.Symbol, "err", err.Error()))
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		res, err := ec.Place(p.Symbol, p.Side, p.Type, p.Price, p.Quantity)
		if err != nil {
			risk.Release(acct, p.Side, p.Price, p.Quantity)
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if pw != nil {
			pw.EnqueueOrder(persist.OrderRecord{
				OrderID: res.OrderID, Symbol: p.Symbol, Side: p.Side,
				Type: p.Type, Price: p.Price, Quantity: p.Quantity,
			})
			for _, t := range res.Trades {
				pw.EnqueueTrade(persist.TradeRecord{
					Symbol: p.Symbol,
					BuyOrderID: t.BuyOrderID, SellOrderID: t.SellOrderID,
					Price: t.Price, Quantity: t.Quantity,
				})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"orderId": res.OrderID,
			"trades":  res.Trades,
		})
	})

	mux.HandleFunc("/cancel", func(w http.ResponseWriter, r *http.Request) {
		if ec == nil {
			http.Error(w, "engine unavailable", http.StatusServiceUnavailable)
			return
		}
		var b cancelReq
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ok, err := ec.Cancel(b.OrderID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"cancelled": ok})
	})

	mux.HandleFunc("/orderbook", func(w http.ResponseWriter, r *http.Request) {
		if ec == nil {
			http.Error(w, "engine unavailable", http.StatusServiceUnavailable)
			return
		}
		sym := r.URL.Query().Get("symbol")
		snap, err := ec.Snapshot(sym, 0)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"symbol": sym,
			"bids":   snap.Bids,
			"asks":   snap.Asks,
		})
	})

	mux.HandleFunc("/trades", func(w http.ResponseWriter, r *http.Request) {
		sym := r.URL.Query().Get("symbol")
		if pr == nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"symbol": sym, "trades": []any{},
				"note": "persistence disabled",
			})
			return
		}
		limit := 100
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				limit = n
			}
		}
		rows, err := pr.RecentTrades(sym, limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"symbol": sym,
			"trades": rows,
		})
	})

	mux.HandleFunc("/stats", func(w http.ResponseWriter, _ *http.Request) {
		out := map[string]any{"engine": ec != nil}
		if pw != nil {
			fo, ft, do, dt := pw.Stats()
			out["persist"] = map[string]uint64{
				"flushedOrders": fo, "flushedTrades": ft,
				"droppedOrders": do, "droppedTrades": dt,
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	})

	mux.HandleFunc("/risk", func(w http.ResponseWriter, r *http.Request) {
		acct := r.URL.Query().Get("account")
		if acct == "" {
			acct = "default"
		}
		bal, openN, lim := risk.Snapshot(acct)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"account":       acct,
			"balance":       bal,
			"openNotional":  openN,
			"limits":        lim,
		})
	})

	logj.Info("http.listen", logj.F("addr", *addr, "engine", *engineAddr))
	log.Fatal(http.ListenAndServe(*addr, mux))
}
