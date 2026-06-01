// Tiny FIX 4.4 server simulation. Speaks just enough of the protocol to
// accept NewOrderSingle / OrderCancelRequest from a single counterparty,
// forward to the C++ matching engine, and stream ExecutionReports back.
//
// Supported message types:
//
//	A  Logon         (responds with Logon)
//	0  Heartbeat     (echoed)
//	1  TestRequest   (responds with Heartbeat)
//	5  Logout        (responds with Logout, closes)
//	D  NewOrderSingle    -> engine.Place -> 8 ExecutionReport (NEW + FILL/PART/REJECT)
//	F  OrderCancelRequest -> engine.Cancel -> 8 ExecutionReport (CANCELED / REJECT)
//
// FIX wire format: tag=value followed by SOH (\x01). Each message ends with
// 10=NNN<SOH> checksum (sum of bytes mod 256, three digits).
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/example/order-matching-engine/fix-gateway/internal/engineclient"
	"github.com/example/order-matching-engine/fix-gateway/internal/logj"
)

const SOH = '\x01'

func main() {
	addr := flag.String("addr", ":9101", "FIX listen address")
	engineAddr := flag.String("engine", "127.0.0.1:9001", "engine command port")
	senderCompID := flag.String("sender", "OME", "SenderCompID we use when sending")
	flag.Parse()

	logj.SetService("fix-gateway")

	ec, err := engineclient.Dial(*engineAddr)
	if err != nil {
		logj.Error("engine.dial.failed", logj.F("err", err.Error()))
		os.Exit(1)
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		logj.Error("listen.failed", logj.F("err", err.Error()))
		os.Exit(1)
	}
	logj.Info("fix.listen", logj.F("addr", *addr, "engine", *engineAddr))

	for {
		c, err := ln.Accept()
		if err != nil {
			logj.Warn("accept.error", logj.F("err", err.Error()))
			continue
		}
		go handleSession(c, ec, *senderCompID)
	}
}

// session holds per-connection state.
type session struct {
	conn      net.Conn
	mu        sync.Mutex // serialises writes
	outSeq    uint64
	sender    string
	target    string // counterparty's SenderCompID
	loggedOn  bool
}

func handleSession(c net.Conn, ec *engineclient.Client, sender string) {
	s := &session{conn: c, sender: sender}
	defer c.Close()
	br := bufio.NewReaderSize(c, 64*1024)
	for {
		msg, err := readFIX(br)
		if err != nil {
			if err != io.EOF {
				logj.Warn("fix.read.error", logj.F("err", err.Error()))
			}
			return
		}
		s.handle(msg, ec)
	}
}

func (s *session) handle(m map[string]string, ec *engineclient.Client) {
	mt := m["35"]
	switch mt {
	case "A": // Logon
		s.target = m["49"]
		s.loggedOn = true
		logj.Info("fix.logon", logj.F("counterparty", s.target))
		s.send(map[string]string{
			"35":  "A",
			"98":  "0",   // EncryptMethod=None
			"108": "30",  // HeartBtInt
		})
	case "0": // Heartbeat - no-op
	case "1": // TestRequest
		s.send(map[string]string{"35": "0", "112": m["112"]})
	case "5": // Logout
		s.send(map[string]string{"35": "5"})
		s.loggedOn = false
		_ = s.conn.Close()
	case "D": // NewOrderSingle
		s.handleNewOrder(m, ec)
	case "F": // OrderCancelRequest
		s.handleCancel(m, ec)
	default:
		logj.Warn("fix.unknown.msgtype", logj.F("mt", mt))
	}
}

func (s *session) handleNewOrder(m map[string]string, ec *engineclient.Client) {
	clOrdID := m["11"]
	symbol := m["55"]
	sideTag := m["54"] // 1=BUY, 2=SELL
	side := "BUY"
	if sideTag == "2" {
		side = "SELL"
	}
	otype := "LIMIT"
	if m["40"] == "1" { // OrdType: 1=MARKET, 2=LIMIT
		otype = "MARKET"
	}
	price, _ := strconv.ParseFloat(m["44"], 64)
	qty, _ := strconv.ParseUint(m["38"], 10, 64)

	res, err := ec.Place(symbol, side, otype, price, qty)
	if err != nil {
		s.sendExecReport(clOrdID, "0", "8", symbol, sideTag, qty, price, 0, 0, err.Error())
		return
	}
	// Initial NEW report (39=0, 150=0).
	s.sendExecReport(clOrdID, fmt.Sprintf("%d", res.OrderID), "0", symbol, sideTag, qty, price, 0, 0, "")
	// Per-trade fills.
	var cumQty uint64
	for _, t := range res.Trades {
		cumQty += t.Quantity
		execType := "1" // PARTIAL_FILL
		ordStatus := "1"
		if cumQty >= qty {
			execType = "2" // FILL
			ordStatus = "2"
		}
		s.sendExecReport(clOrdID, fmt.Sprintf("%d", res.OrderID), execType, symbol, sideTag,
			qty, price, t.Quantity, t.Price, "")
		_ = ordStatus
	}
}

func (s *session) handleCancel(m map[string]string, ec *engineclient.Client) {
	clOrdID := m["11"]
	origID := m["41"] // OrigClOrdID — we expect the engine orderId to be put here.
	id, _ := strconv.ParseUint(origID, 10, 64)
	ok, err := ec.Cancel(id)
	status := "4" // CANCELED
	execType := "4"
	reason := ""
	if err != nil || !ok {
		status = "8" // REJECTED
		execType = "8"
		if err != nil {
			reason = err.Error()
		} else {
			reason = "not_found"
		}
	}
	s.sendExecReport(clOrdID, origID, execType, m["55"], m["54"], 0, 0, 0, 0, reason)
	_ = status
}

// sendExecReport composes a 35=8 message.
//
//	clOrdID, orderID — string IDs to echo back
//	execType         — 0=NEW 1=PARTIAL 2=FILL 4=CANCELED 8=REJECTED
//	side             — "1"|"2"
//	orderQty         — total order qty
//	price            — order price
//	lastQty/lastPx   — fill leg (0 when none)
//	text             — optional rejection reason
func (s *session) sendExecReport(clOrdID, orderID, execType, symbol, side string,
	orderQty uint64, price float64, lastQty uint64, lastPx float64, text string) {
	fields := map[string]string{
		"35":  "8",
		"11":  clOrdID,
		"37":  orderID,
		"17":  fmt.Sprintf("E%d", time.Now().UnixNano()), // ExecID
		"150": execType,
		"39":  execType, // OrdStatus mirrors execType for our subset
		"55":  symbol,
		"54":  side,
		"38":  strconv.FormatUint(orderQty, 10),
		"44":  strconv.FormatFloat(price, 'f', -1, 64),
	}
	if lastQty > 0 {
		fields["32"] = strconv.FormatUint(lastQty, 10)
		fields["31"] = strconv.FormatFloat(lastPx, 'f', -1, 64)
	}
	if text != "" {
		fields["58"] = text
	}
	s.send(fields)
}

// send writes a FIX message: builds 8/9 header + payload + 10 checksum.
// Tag order in the body is non-deterministic except 8 (BeginString),
// 9 (BodyLength), 35 (MsgType) which must come first.
func (s *session) send(fields map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outSeq++

	// Mandatory header tags.
	body := strings.Builder{}
	mt := fields["35"]
	delete(fields, "35")
	body.WriteString("35=" + mt)
	body.WriteByte(SOH)
	body.WriteString("49=" + s.sender)
	body.WriteByte(SOH)
	body.WriteString("56=" + s.target)
	body.WriteByte(SOH)
	body.WriteString("34=" + strconv.FormatUint(s.outSeq, 10))
	body.WriteByte(SOH)
	body.WriteString("52=" + time.Now().UTC().Format("20060102-15:04:05.000"))
	body.WriteByte(SOH)
	for k, v := range fields {
		body.WriteString(k + "=" + v)
		body.WriteByte(SOH)
	}

	header := "8=FIX.4.4" + string(SOH) + "9=" + strconv.Itoa(body.Len()) + string(SOH)
	full := header + body.String()
	cs := 0
	for i := 0; i < len(full); i++ {
		cs += int(full[i])
	}
	full += "10=" + fmt.Sprintf("%03d", cs%256) + string(SOH)
	if _, err := s.conn.Write([]byte(full)); err != nil {
		logj.Warn("fix.write.error", logj.F("err", err.Error()))
	}
}

// readFIX reads one FIX message: it streams bytes until 10=NNN<SOH> appears
// after the body. We rely on the 9= BodyLength to know the body size.
func readFIX(br *bufio.Reader) (map[string]string, error) {
	// Read tag 8=FIX.4.4 SOH
	begin, err := readField(br)
	if err != nil {
		return nil, err
	}
	if begin[0] != "8" {
		return nil, fmt.Errorf("fix: expected 8=, got %v", begin)
	}
	bl, err := readField(br)
	if err != nil {
		return nil, err
	}
	if bl[0] != "9" {
		return nil, fmt.Errorf("fix: expected 9=, got %v", bl)
	}
	bodyLen, err := strconv.Atoi(bl[1])
	if err != nil {
		return nil, err
	}
	bodyBuf := make([]byte, bodyLen)
	if _, err := io.ReadFull(br, bodyBuf); err != nil {
		return nil, err
	}
	// Then 10=NNN SOH checksum field.
	if _, err := readField(br); err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for _, kv := range strings.Split(strings.TrimRight(string(bodyBuf), string(SOH)), string(SOH)) {
		if kv == "" {
			continue
		}
		i := strings.IndexByte(kv, '=')
		if i < 0 {
			continue
		}
		out[kv[:i]] = kv[i+1:]
	}
	return out, nil
}

// readField reads bytes up to and including SOH and returns ["tag","value"].
func readField(br *bufio.Reader) ([2]string, error) {
	var (
		tag    strings.Builder
		val    strings.Builder
		seenEq bool
	)
	for {
		b, err := br.ReadByte()
		if err != nil {
			return [2]string{}, err
		}
		if b == SOH {
			break
		}
		if !seenEq {
			if b == '=' {
				seenEq = true
				continue
			}
			tag.WriteByte(b)
		} else {
			val.WriteByte(b)
		}
	}
	return [2]string{tag.String(), val.String()}, nil
}
