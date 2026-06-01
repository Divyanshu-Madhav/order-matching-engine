// WebSocket fan-out for matching-engine trade events.
//
// Architecture:
//   - One goroutine connects to the engine event port (default 127.0.0.1:9002),
//     reads newline-delimited "T <symbol> <buyId> <sellId> <price> <qty> <ns>"
//     lines, parses them into Trade structs, and pushes each to a hub.
//   - The hub fans events out to all subscribed clients filtered by symbol.
//   - Clients connect to ws://host:8081/stream?symbol=BTC-USD and receive
//     JSON text frames: {"type":"trade", ...}.
//
// Implements RFC 6455 server-side framing inline (text frames only, no
// fragmentation, no extensions) to avoid third-party deps.
package main

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/example/order-matching-engine/websocket-server/internal/logj"
)

// ---------------------------------------------------------------------------
// Trade event + hub
// ---------------------------------------------------------------------------

type Trade struct {
	Type        string  `json:"type"`
	Symbol      string  `json:"symbol"`
	BuyOrderID  uint64  `json:"buyOrderId"`
	SellOrderID uint64  `json:"sellOrderId"`
	Price       float64 `json:"price"`
	Quantity    uint64  `json:"quantity"`
	Timestamp   uint64  `json:"timestamp"`
}

type Ticker struct {
	Type      string  `json:"type"`
	Symbol    string  `json:"symbol"`
	BestBid   float64 `json:"bestBid"`
	BestAsk   float64 `json:"bestAsk"`
	Timestamp uint64  `json:"timestamp"`
}

type Book struct {
	Type      string  `json:"type"`
	Symbol    string  `json:"symbol"`
	BidPrice  float64 `json:"bidPrice"`
	BidQty    uint64  `json:"bidQty"`
	AskPrice  float64 `json:"askPrice"`
	AskQty    uint64  `json:"askQty"`
	Timestamp uint64  `json:"timestamp"`
}

type subscriber struct {
	symbol string // "" == all symbols
	ch     chan []byte
}

type hub struct {
	mu   sync.RWMutex
	subs map[*subscriber]struct{}
}

func newHub() *hub { return &hub{subs: make(map[*subscriber]struct{})} }

func (h *hub) add(s *subscriber) {
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
}

func (h *hub) remove(s *subscriber) {
	h.mu.Lock()
	if _, ok := h.subs[s]; ok {
		delete(h.subs, s)
		close(s.ch)
	}
	h.mu.Unlock()
}

func (h *hub) publish(symbol string, payload []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for s := range h.subs {
		if s.symbol != "" && s.symbol != symbol {
			continue
		}
		select {
		case s.ch <- payload:
		default:
			// Slow consumer: drop rather than block the event reader.
		}
	}
}

// ---------------------------------------------------------------------------
// Engine event-port reader
// ---------------------------------------------------------------------------

func runEngineReader(addr string, h *hub) {
	for {
		conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
		if err != nil {
			logj.Warn("engine.dial.retry", logj.F("addr", addr, "err", err.Error()))
			time.Sleep(2 * time.Second)
			continue
		}
		logj.Info("engine.connected", logj.F("addr", addr))
		readEngineLines(conn, h)
		logj.Warn("engine.disconnected", logj.F("addr", addr))
		_ = conn.Close()
		time.Sleep(time.Second)
	}
}

func readEngineLines(r io.Reader, h *hub) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if len(line) < 3 || line[1] != ' ' {
			continue
		}
		f := strings.Fields(line)
		switch f[0] {
		case "T":
			if len(f) != 7 {
				continue
			}
			bid, _ := strconv.ParseUint(f[2], 10, 64)
			sid, _ := strconv.ParseUint(f[3], 10, 64)
			px, _ := strconv.ParseFloat(f[4], 64)
			qty, _ := strconv.ParseUint(f[5], 10, 64)
			ns, _ := strconv.ParseUint(f[6], 10, 64)
			payload, err := json.Marshal(&Trade{
				Type: "trade", Symbol: f[1],
				BuyOrderID: bid, SellOrderID: sid,
				Price: px, Quantity: qty, Timestamp: ns,
			})
			if err == nil {
				h.publish(f[1], payload)
			}
		case "K":
			if len(f) != 5 {
				continue
			}
			bb, _ := strconv.ParseFloat(f[2], 64)
			ba, _ := strconv.ParseFloat(f[3], 64)
			ns, _ := strconv.ParseUint(f[4], 10, 64)
			payload, err := json.Marshal(&Ticker{
				Type: "ticker", Symbol: f[1],
				BestBid: bb, BestAsk: ba, Timestamp: ns,
			})
			if err == nil {
				h.publish(f[1], payload)
			}
		case "D":
			if len(f) != 7 {
				continue
			}
			bp, _ := strconv.ParseFloat(f[2], 64)
			bq, _ := strconv.ParseUint(f[3], 10, 64)
			ap, _ := strconv.ParseFloat(f[4], 64)
			aq, _ := strconv.ParseUint(f[5], 10, 64)
			ns, _ := strconv.ParseUint(f[6], 10, 64)
			payload, err := json.Marshal(&Book{
				Type: "book", Symbol: f[1],
				BidPrice: bp, BidQty: bq,
				AskPrice: ap, AskQty: aq, Timestamp: ns,
			})
			if err == nil {
				h.publish(f[1], payload)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Minimal WebSocket server (RFC 6455, text frames, no extensions)
// ---------------------------------------------------------------------------

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

func wsAcceptKey(clientKey string) string {
	h := sha1.New()
	h.Write([]byte(clientKey + wsGUID))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func wsHandshake(w http.ResponseWriter, r *http.Request) (net.Conn, *bufio.ReadWriter, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return nil, nil, errors.New("not a websocket request")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		return nil, nil, errors.New("missing Sec-WebSocket-Key")
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijack unsupported")
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return nil, nil, err
	}

	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + wsAcceptKey(key) + "\r\n\r\n"
	if _, err := brw.WriteString(resp); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	if err := brw.Flush(); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	return conn, brw, nil
}

// writeTextFrame writes a single unfragmented text frame (server → client,
// no mask). Caller must serialize writes per connection.
func writeTextFrame(w io.Writer, payload []byte) error {
	var hdr [10]byte
	hdr[0] = 0x81 // FIN | opcode=1 (text)
	n := len(payload)
	var hLen int
	switch {
	case n < 126:
		hdr[1] = byte(n)
		hLen = 2
	case n < 65536:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hLen = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hLen = 10
	}
	if _, err := w.Write(hdr[:hLen]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// drainClient reads frames from the client and discards them. We watch for
// close so the writer goroutine can exit cleanly.
func drainClient(r io.Reader) {
	buf := make([]byte, 1024)
	for {
		var hdr [2]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return
		}
		opcode := hdr[0] & 0x0F
		masked := hdr[1]&0x80 != 0
		plen := uint64(hdr[1] & 0x7F)
		switch plen {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(r, ext[:]); err != nil {
				return
			}
			plen = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(r, ext[:]); err != nil {
				return
			}
			plen = binary.BigEndian.Uint64(ext[:])
		}
		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(r, maskKey[:]); err != nil {
				return
			}
		}
		left := plen
		for left > 0 {
			n := uint64(len(buf))
			if n > left {
				n = left
			}
			m, err := io.ReadFull(r, buf[:n])
			if err != nil {
				return
			}
			left -= uint64(m)
		}
		if opcode == 0x8 { // close
			return
		}
	}
}

func handleStream(h *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		symbol := r.URL.Query().Get("symbol")

		conn, brw, err := wsHandshake(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer conn.Close()

		sub := &subscriber{symbol: symbol, ch: make(chan []byte, 256)}
		h.add(sub)
		defer h.remove(sub)

		done := make(chan struct{})
		go func() {
			drainClient(brw.Reader)
			close(done)
		}()

		var writeMu sync.Mutex
		ping := time.NewTicker(30 * time.Second)
		defer ping.Stop()

		for {
			select {
			case payload, ok := <-sub.ch:
				if !ok {
					return
				}
				writeMu.Lock()
				err := writeTextFrame(conn, payload)
				writeMu.Unlock()
				if err != nil {
					return
				}
			case <-ping.C:
				writeMu.Lock()
				err := writeTextFrame(conn, []byte(`{"type":"ping"}`))
				writeMu.Unlock()
				if err != nil {
					return
				}
			case <-done:
				return
			}
		}
	}
}

func main() {
	addr := flag.String("addr", ":8081", "HTTP listen address")
	engineEvtAddr := flag.String("engine-events", "127.0.0.1:9002", "engine event port")
	flag.Parse()

	h := newHub()
	go runEngineReader(*engineEvtAddr, h)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/stream", handleStream(h))

	logj.Info("http.listen", logj.F("addr", *addr, "engineEvents", *engineEvtAddr))
	log.Fatal(http.ListenAndServe(*addr, mux))
}
