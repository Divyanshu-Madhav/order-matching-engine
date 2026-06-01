// Package persist runs an async PostgreSQL writer for trades and orders.
//
// Producers (HTTP handlers) push records onto a buffered channel via Enqueue*
// methods. A single background goroutine drains the channel, batches rows, and
// flushes either when the batch is full or every flushInterval. The writer is
// best-effort — if Postgres is down or the channel is full, records are
// dropped with a counter increment rather than blocking the hot path.
//
// To keep the dependency footprint zero we speak the PostgreSQL v3 wire
// protocol directly (simple-query only). This is sufficient for INSERTs and
// avoids pulling in pq/pgx.
package persist

import (
	"bufio"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// ---------------------------------------------------------------------------
// Public records
// ---------------------------------------------------------------------------

type OrderRecord struct {
	OrderID  uint64
	Symbol   string
	Side     string // BUY | SELL
	Type     string // LIMIT | MARKET
	Price    float64
	Quantity uint64
}

type TradeRecord struct {
	Symbol      string
	BuyOrderID  uint64
	SellOrderID uint64
	Price       float64
	Quantity    uint64
}

// ---------------------------------------------------------------------------
// Writer
// ---------------------------------------------------------------------------

type Writer struct {
	dsn            string
	orders         chan OrderRecord
	trades         chan TradeRecord
	batchSize      int
	flushInterval  time.Duration
	droppedOrders  atomic.Uint64
	droppedTrades  atomic.Uint64
	flushedOrders  atomic.Uint64
	flushedTrades  atomic.Uint64
}

type Options struct {
	BufferSize    int           // channel capacity per record type (default 4096)
	BatchSize     int           // rows per INSERT (default 256)
	FlushInterval time.Duration // max wait between flushes (default 200ms)
}

func NewWriter(dsn string, opts Options) *Writer {
	if opts.BufferSize <= 0 {
		opts.BufferSize = 4096
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 256
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = 200 * time.Millisecond
	}
	return &Writer{
		dsn:           dsn,
		orders:        make(chan OrderRecord, opts.BufferSize),
		trades:        make(chan TradeRecord, opts.BufferSize),
		batchSize:     opts.BatchSize,
		flushInterval: opts.FlushInterval,
	}
}

// EnqueueOrder is non-blocking. Returns false if the buffer is full.
func (w *Writer) EnqueueOrder(o OrderRecord) bool {
	select {
	case w.orders <- o:
		return true
	default:
		w.droppedOrders.Add(1)
		return false
	}
}

func (w *Writer) EnqueueTrade(t TradeRecord) bool {
	select {
	case w.trades <- t:
		return true
	default:
		w.droppedTrades.Add(1)
		return false
	}
}

func (w *Writer) Stats() (flushedOrders, flushedTrades, droppedOrders, droppedTrades uint64) {
	return w.flushedOrders.Load(), w.flushedTrades.Load(),
		w.droppedOrders.Load(), w.droppedTrades.Load()
}

// Run blocks; spawn it in a goroutine. It auto-reconnects on failure.
func (w *Writer) Run() {
	for {
		conn, err := dialPg(w.dsn)
		if err != nil {
			log.Printf("persist: pg dial failed: %v (retry in 3s)", err)
			time.Sleep(3 * time.Second)
			continue
		}
		log.Printf("persist: connected to postgres")
		w.loop(conn)
		_ = conn.Close()
		log.Printf("persist: connection lost, reconnecting")
		time.Sleep(time.Second)
	}
}

func (w *Writer) loop(conn *pgConn) {
	tick := time.NewTicker(w.flushInterval)
	defer tick.Stop()

	var orderBuf []OrderRecord
	var tradeBuf []TradeRecord

	flush := func() {
		if len(orderBuf) > 0 {
			if err := conn.exec(buildOrderInsert(orderBuf)); err != nil {
				log.Printf("persist: order insert failed: %v", err)
				// reconnect by returning from loop
				panic(connLost{err})
			}
			w.flushedOrders.Add(uint64(len(orderBuf)))
			orderBuf = orderBuf[:0]
		}
		if len(tradeBuf) > 0 {
			if err := conn.exec(buildTradeInsert(tradeBuf)); err != nil {
				log.Printf("persist: trade insert failed: %v", err)
				panic(connLost{err})
			}
			w.flushedTrades.Add(uint64(len(tradeBuf)))
			tradeBuf = tradeBuf[:0]
		}
	}

	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(connLost); !ok {
				panic(r)
			}
		}
	}()

	for {
		select {
		case o := <-w.orders:
			orderBuf = append(orderBuf, o)
			if len(orderBuf) >= w.batchSize {
				flush()
			}
		case t := <-w.trades:
			tradeBuf = append(tradeBuf, t)
			if len(tradeBuf) >= w.batchSize {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}

type connLost struct{ err error }

// ---------------------------------------------------------------------------
// SQL builders
// ---------------------------------------------------------------------------

func sqlEscape(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func buildOrderInsert(rows []OrderRecord) string {
	var b strings.Builder
	b.WriteString("INSERT INTO orders(order_id,symbol,side,type,price,quantity,remaining,status) VALUES ")
	for i, o := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "(%d,%s,%s,%s,%g,%d,%d,'NEW')",
			o.OrderID, sqlEscape(o.Symbol), sqlEscape(o.Side), sqlEscape(o.Type),
			o.Price, o.Quantity, o.Quantity)
	}
	b.WriteString(" ON CONFLICT (order_id) DO NOTHING")
	return b.String()
}

func buildTradeInsert(rows []TradeRecord) string {
	var b strings.Builder
	b.WriteString("INSERT INTO trades(symbol,buy_order_id,sell_order_id,price,quantity) VALUES ")
	for i, t := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "(%s,%d,%d,%g,%d)",
			sqlEscape(t.Symbol), t.BuyOrderID, t.SellOrderID, t.Price, t.Quantity)
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// Minimal PostgreSQL v3 wire protocol (simple-query + md5/cleartext auth)
// ---------------------------------------------------------------------------

type pgConn struct {
	conn net.Conn
	r    *bufio.Reader
}

// dialPg parses a "postgres://user:pass@host:port/db" DSN, opens a TCP
// connection, performs StartupMessage + auth.
func dialPg(dsn string) (*pgConn, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return nil, fmt.Errorf("unsupported scheme: %s", u.Scheme)
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":5432"
	}
	user := u.User.Username()
	pass, _ := u.User.Password()
	db := strings.TrimPrefix(u.Path, "/")

	conn, err := net.DialTimeout("tcp", host, 5*time.Second)
	if err != nil {
		return nil, err
	}
	pc := &pgConn{conn: conn, r: bufio.NewReader(conn)}

	if err := pc.startup(user, db); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := pc.authenticate(user, pass); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return pc, nil
}

func (p *pgConn) Close() error { return p.conn.Close() }

func (p *pgConn) startup(user, db string) error {
	// StartupMessage: int32 length, int32 protocol(196608), key/value pairs, \0
	var body []byte
	body = append(body, 0, 3, 0, 0) // protocol 3.0
	body = append(body, []byte("user\x00"+user+"\x00")...)
	if db != "" {
		body = append(body, []byte("database\x00"+db+"\x00")...)
	}
	body = append(body, []byte("client_encoding\x00UTF8\x00")...)
	body = append(body, 0)

	pkt := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(pkt[:4], uint32(4+len(body)))
	copy(pkt[4:], body)
	_, err := p.conn.Write(pkt)
	return err
}

func (p *pgConn) authenticate(user, pass string) error {
	for {
		typ, payload, err := p.readMessage()
		if err != nil {
			return err
		}
		switch typ {
		case 'R': // Authentication
			if len(payload) < 4 {
				return errors.New("short auth msg")
			}
			authType := binary.BigEndian.Uint32(payload[:4])
			switch authType {
			case 0: // OK
				return p.waitReadyForQuery()
			case 3: // cleartext
				if err := p.writeCleartextPassword(pass); err != nil {
					return err
				}
			case 5: // md5
				if len(payload) < 8 {
					return errors.New("short md5 salt")
				}
				salt := payload[4:8]
				if err := p.writeMD5Password(user, pass, salt); err != nil {
					return err
				}
			default:
				return fmt.Errorf("unsupported auth type %d (need cleartext or md5; SCRAM not implemented)", authType)
			}
		case 'E':
			return fmt.Errorf("postgres error: %s", parseErr(payload))
		default:
			return fmt.Errorf("unexpected msg %c during auth", typ)
		}
	}
}

func (p *pgConn) writeCleartextPassword(pass string) error {
	body := append([]byte(pass), 0)
	return p.writeMessage('p', body)
}

func (p *pgConn) writeMD5Password(user, pass string, salt []byte) error {
	inner := md5.Sum([]byte(pass + user))
	innerHex := hex.EncodeToString(inner[:])
	outer := md5.Sum(append([]byte(innerHex), salt...))
	token := "md5" + hex.EncodeToString(outer[:])
	body := append([]byte(token), 0)
	return p.writeMessage('p', body)
}

func (p *pgConn) waitReadyForQuery() error {
	for {
		typ, payload, err := p.readMessage()
		if err != nil {
			return err
		}
		switch typ {
		case 'Z':
			return nil
		case 'E':
			return fmt.Errorf("postgres error: %s", parseErr(payload))
		case 'S', 'K', 'N':
			// ParameterStatus / BackendKeyData / NoticeResponse — ignore
		default:
			// ignore unknown
		}
	}
}

func (p *pgConn) exec(sql string) error {
	body := append([]byte(sql), 0)
	if err := p.writeMessage('Q', body); err != nil {
		return err
	}
	for {
		typ, payload, err := p.readMessage()
		if err != nil {
			return err
		}
		switch typ {
		case 'C': // CommandComplete
		case 'Z': // ReadyForQuery
			return nil
		case 'E':
			// Drain until ReadyForQuery so the connection stays usable.
			errMsg := parseErr(payload)
			for {
				t2, _, err2 := p.readMessage()
				if err2 != nil {
					return err2
				}
				if t2 == 'Z' {
					break
				}
			}
			return fmt.Errorf("postgres error: %s", errMsg)
		case 'T', 'D', 'I', 'N', 'S':
			// row description / row data / empty / notice / param status — ignore
		default:
		}
	}
}

func (p *pgConn) writeMessage(typ byte, body []byte) error {
	hdr := make([]byte, 5)
	hdr[0] = typ
	binary.BigEndian.PutUint32(hdr[1:5], uint32(4+len(body)))
	if _, err := p.conn.Write(hdr); err != nil {
		return err
	}
	_, err := p.conn.Write(body)
	return err
}

func (p *pgConn) readMessage() (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(p.r, hdr[:]); err != nil {
		return 0, nil, err
	}
	typ := hdr[0]
	length := binary.BigEndian.Uint32(hdr[1:5])
	if length < 4 {
		return 0, nil, fmt.Errorf("bad msg length %d", length)
	}
	payload := make([]byte, length-4)
	if _, err := io.ReadFull(p.r, payload); err != nil {
		return 0, nil, err
	}
	return typ, payload, nil
}

func parseErr(payload []byte) string {
	parts := []string{}
	for i := 0; i < len(payload); {
		field := payload[i]
		if field == 0 {
			break
		}
		i++
		end := i
		for end < len(payload) && payload[end] != 0 {
			end++
		}
		parts = append(parts, fmt.Sprintf("%c=%s", field, string(payload[i:end])))
		i = end + 1
	}
	return strings.Join(parts, " ")
}
