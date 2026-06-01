// Package engineclient is a thin TCP client for the C++ matching engine.
// Protocol is documented in engine/include/engine/protocol.hpp.
package engineclient

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

type Trade struct {
	BuyOrderID  uint64
	SellOrderID uint64
	Price       float64
	Quantity    uint64
}

type PlaceResult struct {
	OrderID uint64
	Trades  []Trade
}

type Level struct {
	Price    float64
	Quantity uint64
}

type Snapshot struct {
	Bids []Level
	Asks []Level
}

// Client is safe for concurrent use; requests are serialized over a single
// connection. For higher throughput, pool multiple Clients.
type Client struct {
	mu     sync.Mutex
	conn   net.Conn
	reader *bufio.Reader
	nextID atomic.Uint64
}

func Dial(addr string) (*Client, error) {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	return &Client{conn: c, reader: bufio.NewReader(c)}, nil
}

func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) reqID() string {
	return strconv.FormatUint(c.nextID.Add(1), 10)
}

// send writes the line and returns the lines until "E" terminator.
func (c *Client) send(line string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.conn.Write([]byte(line)); err != nil {
		return nil, err
	}
	var lines []string
	for {
		l, err := c.reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		l = strings.TrimRight(l, "\n")
		if l == "E" {
			return lines, nil
		}
		lines = append(lines, l)
	}
}

func (c *Client) Place(symbol, side, otype string, price float64, qty uint64) (*PlaceResult, error) {
	sideTok := "B"
	if strings.EqualFold(side, "SELL") || side == "S" {
		sideTok = "S"
	}
	typeTok := "L"
	if strings.EqualFold(otype, "MARKET") || otype == "M" {
		typeTok = "M"
	}
	id := c.reqID()
	line := fmt.Sprintf("P %s %s %s %s %g %d\n", id, symbol, sideTok, typeTok, price, qty)
	lines, err := c.send(line)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, errors.New("empty response")
	}
	// R <reqId> OK <orderId> <numTrades>
	head := strings.Fields(lines[0])
	if len(head) < 5 || head[0] != "R" || head[2] != "OK" {
		return nil, fmt.Errorf("engine error: %s", lines[0])
	}
	orderID, _ := strconv.ParseUint(head[3], 10, 64)
	res := &PlaceResult{OrderID: orderID}
	for _, l := range lines[1:] {
		f := strings.Fields(l)
		if len(f) != 5 || f[0] != "T" {
			continue
		}
		bid, _ := strconv.ParseUint(f[1], 10, 64)
		sid, _ := strconv.ParseUint(f[2], 10, 64)
		px, _ := strconv.ParseFloat(f[3], 64)
		q, _ := strconv.ParseUint(f[4], 10, 64)
		res.Trades = append(res.Trades, Trade{bid, sid, px, q})
	}
	return res, nil
}

func (c *Client) Cancel(orderID uint64) (bool, error) {
	id := c.reqID()
	lines, err := c.send(fmt.Sprintf("C %s %d\n", id, orderID))
	if err != nil {
		return false, err
	}
	if len(lines) == 0 {
		return false, errors.New("empty response")
	}
	f := strings.Fields(lines[0])
	if len(f) < 4 || f[2] != "OK" {
		return false, fmt.Errorf("engine error: %s", lines[0])
	}
	return f[3] == "1", nil
}

func (c *Client) Snapshot(symbol string, depth int) (*Snapshot, error) {
	id := c.reqID()
	lines, err := c.send(fmt.Sprintf("S %s %s %d\n", id, symbol, depth))
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, errors.New("empty response")
	}
	if !strings.HasPrefix(lines[0], "R "+id+" OK") {
		return nil, fmt.Errorf("engine error: %s", lines[0])
	}
	snap := &Snapshot{}
	for _, l := range lines[1:] {
		f := strings.Fields(l)
		if len(f) != 3 {
			continue
		}
		px, _ := strconv.ParseFloat(f[1], 64)
		q, _ := strconv.ParseUint(f[2], 10, 64)
		switch f[0] {
		case "B":
			snap.Bids = append(snap.Bids, Level{px, q})
		case "A":
			snap.Asks = append(snap.Asks, Level{px, q})
		}
	}
	return snap, nil
}
