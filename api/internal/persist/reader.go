package persist

import (
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"
)

// Reader is a small read-only Postgres connection used by GET endpoints.
// Separate from Writer to avoid contention on the writer's batch loop.
type Reader struct {
	dsn  string
	mu   sync.Mutex
	conn *pgConn
}

func NewReader(dsn string) *Reader { return &Reader{dsn: dsn} }

func (r *Reader) ensure() error {
	if r.conn != nil {
		return nil
	}
	c, err := dialPg(r.dsn)
	if err != nil {
		return err
	}
	r.conn = c
	return nil
}

// TradeRow is the projection returned by RecentTrades.
type TradeRow struct {
	Symbol      string  `json:"symbol"`
	Price       float64 `json:"price"`
	Quantity    uint64  `json:"quantity"`
	BuyOrderID  uint64  `json:"buyOrderId"`
	SellOrderID uint64  `json:"sellOrderId"`
	ExecutedAt  string  `json:"executedAt"`
}

// RecentTrades returns the most recent N trades for a symbol.
func (r *Reader) RecentTrades(symbol string, limit int) ([]TradeRow, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ensure(); err != nil {
		return nil, err
	}
	q := fmt.Sprintf(
		"SELECT symbol, price::text, quantity, buy_order_id, sell_order_id, executed_at::text "+
			"FROM trades WHERE symbol = %s ORDER BY trade_id DESC LIMIT %d",
		sqlEscape(symbol), limit,
	)
	rows, err := r.conn.query(q)
	if err != nil {
		// Reset connection on error so next call reconnects.
		_ = r.conn.Close()
		r.conn = nil
		return nil, err
	}
	out := make([]TradeRow, 0, len(rows))
	for _, cols := range rows {
		if len(cols) < 6 {
			continue
		}
		px, _ := strconv.ParseFloat(cols[1], 64)
		qty, _ := strconv.ParseUint(cols[2], 10, 64)
		bid, _ := strconv.ParseUint(cols[3], 10, 64)
		sid, _ := strconv.ParseUint(cols[4], 10, 64)
		out = append(out, TradeRow{
			Symbol: cols[0], Price: px, Quantity: qty,
			BuyOrderID: bid, SellOrderID: sid, ExecutedAt: cols[5],
		})
	}
	return out, nil
}

// query runs a simple-query and returns rows as []string (one slice per row,
// values in column order). nil values become "".
func (p *pgConn) query(sql string) ([][]string, error) {
	body := append([]byte(sql), 0)
	if err := p.writeMessage('Q', body); err != nil {
		return nil, err
	}
	var rows [][]string
	for {
		typ, payload, err := p.readMessage()
		if err != nil {
			return nil, err
		}
		switch typ {
		case 'T': // RowDescription — ignore field metadata, count from D msgs
		case 'D': // DataRow
			row, err := parseDataRow(payload)
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
		case 'C', 'I': // CommandComplete / EmptyQueryResponse
		case 'Z': // ReadyForQuery
			return rows, nil
		case 'E':
			errMsg := parseErr(payload)
			// drain to ReadyForQuery
			for {
				t2, _, err2 := p.readMessage()
				if err2 != nil {
					return nil, err2
				}
				if t2 == 'Z' {
					break
				}
			}
			return nil, fmt.Errorf("postgres error: %s", errMsg)
		case 'N', 'S':
			// notice / parameter status — ignore
		}
	}
}

func parseDataRow(payload []byte) ([]string, error) {
	if len(payload) < 2 {
		return nil, io.ErrShortBuffer
	}
	cols := int(binary.BigEndian.Uint16(payload[:2]))
	out := make([]string, cols)
	off := 2
	for i := 0; i < cols; i++ {
		if off+4 > len(payload) {
			return nil, io.ErrShortBuffer
		}
		l := int32(binary.BigEndian.Uint32(payload[off : off+4]))
		off += 4
		if l == -1 {
			out[i] = ""
			continue
		}
		end := off + int(l)
		if end > len(payload) {
			return nil, io.ErrShortBuffer
		}
		out[i] = string(payload[off:end])
		off = end
	}
	return out, nil
}

// keep the time import in use even when callers don't need it directly.
var _ = time.Time{}
