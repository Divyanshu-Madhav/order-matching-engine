// Bridges the engine's event port (T/K/D lines) to Redis pub/sub channels:
//
//	ome.trades.<symbol>
//	ome.ticker.<symbol>
//	ome.book.<symbol>
//
// Each message is a JSON object identical in shape to what the websocket
// server sends to its clients.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/example/order-matching-engine/redis-bridge/internal/logj"
	"github.com/example/order-matching-engine/redis-bridge/internal/resp"
)

func main() {
	engineAddr := flag.String("engine-events", "127.0.0.1:9002", "engine event port")
	redisAddr := flag.String("redis", "127.0.0.1:6379", "redis host:port")
	flag.Parse()

	logj.SetService("redis-bridge")

	rc := resp.New(*redisAddr)
	defer rc.Close()
	logj.Info("start", logj.F("engine", *engineAddr, "redis", *redisAddr))

	for {
		conn, err := net.DialTimeout("tcp", *engineAddr, 3*time.Second)
		if err != nil {
			logj.Warn("engine.dial.retry", logj.F("err", err.Error()))
			time.Sleep(2 * time.Second)
			continue
		}
		logj.Info("engine.connected", logj.F("addr", *engineAddr))
		readLoop(conn, rc)
		_ = conn.Close()
		logj.Warn("engine.disconnected", nil)
		time.Sleep(time.Second)
	}
}

func readLoop(conn net.Conn, rc *resp.Client) {
	br := bufio.NewReaderSize(conn, 64*1024)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "T":
			if len(f) < 7 {
				continue
			}
			sym := f[1]
			buyID, _ := strconv.ParseUint(f[2], 10, 64)
			sellID, _ := strconv.ParseUint(f[3], 10, 64)
			price, _ := strconv.ParseFloat(f[4], 64)
			qty, _ := strconv.ParseUint(f[5], 10, 64)
			ts, _ := strconv.ParseInt(f[6], 10, 64)
			payload, _ := json.Marshal(map[string]any{
				"type": "trade", "symbol": sym, "buyOrderId": buyID, "sellOrderId": sellID,
				"price": price, "quantity": qty, "ts": ts,
			})
			publish(rc, "ome.trades."+sym, string(payload))
		case "K":
			if len(f) < 5 {
				continue
			}
			sym := f[1]
			bb, _ := strconv.ParseFloat(f[2], 64)
			ba, _ := strconv.ParseFloat(f[3], 64)
			ts, _ := strconv.ParseInt(f[4], 10, 64)
			payload, _ := json.Marshal(map[string]any{
				"type": "ticker", "symbol": sym, "bestBid": bb, "bestAsk": ba, "ts": ts,
			})
			publish(rc, "ome.ticker."+sym, string(payload))
		case "D":
			if len(f) < 7 {
				continue
			}
			sym := f[1]
			bp, _ := strconv.ParseFloat(f[2], 64)
			bq, _ := strconv.ParseUint(f[3], 10, 64)
			ap, _ := strconv.ParseFloat(f[4], 64)
			aq, _ := strconv.ParseUint(f[5], 10, 64)
			ts, _ := strconv.ParseInt(f[6], 10, 64)
			payload, _ := json.Marshal(map[string]any{
				"type": "book", "symbol": sym,
				"bidPrice": bp, "bidQty": bq,
				"askPrice": ap, "askQty": aq,
				"ts": ts,
			})
			publish(rc, "ome.book."+sym, string(payload))
		}
	}
}

func publish(rc *resp.Client, channel, msg string) {
	if _, err := rc.Publish(channel, msg); err != nil {
		// Soft-log; bridge continues. Engine messages drop on the floor when
		// Redis is unreachable (acceptable for a fan-out cache).
		logj.Warn("redis.publish.failed", logj.F("channel", channel, "err", err.Error()))
	}
}
