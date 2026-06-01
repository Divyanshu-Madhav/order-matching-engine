// Tiny zero-dep Redis client implementing only what we need: PUBLISH.
// Speaks the RESP protocol over TCP.
package resp

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"
)

type Client struct {
	addr string
	mu   sync.Mutex
	conn net.Conn
	br   *bufio.Reader
	bw   *bufio.Writer
}

func New(addr string) *Client { return &Client{addr: addr} }

func (c *Client) ensure() error {
	if c.conn != nil {
		return nil
	}
	conn, err := net.DialTimeout("tcp", c.addr, 3*time.Second)
	if err != nil {
		return err
	}
	c.conn = conn
	c.br = bufio.NewReader(conn)
	c.bw = bufio.NewWriter(conn)
	return nil
}

func (c *Client) reset() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
	c.conn = nil
	c.br = nil
	c.bw = nil
}

// Publish sends `PUBLISH channel message` and returns the integer subscriber
// count from Redis. Reconnects on failure.
func (c *Client) Publish(channel, message string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensure(); err != nil {
		return 0, err
	}
	if err := c.writeArray("PUBLISH", channel, message); err != nil {
		c.reset()
		return 0, err
	}
	if err := c.bw.Flush(); err != nil {
		c.reset()
		return 0, err
	}
	n, err := c.readInteger()
	if err != nil {
		c.reset()
		return 0, err
	}
	return n, nil
}

func (c *Client) writeArray(parts ...string) error {
	if _, err := fmt.Fprintf(c.bw, "*%d\r\n", len(parts)); err != nil {
		return err
	}
	for _, p := range parts {
		if _, err := fmt.Fprintf(c.bw, "$%d\r\n", len(p)); err != nil {
			return err
		}
		if _, err := c.bw.WriteString(p); err != nil {
			return err
		}
		if _, err := c.bw.WriteString("\r\n"); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) readLine() (string, error) {
	line, err := c.br.ReadString('\n')
	if err != nil {
		return "", err
	}
	if len(line) < 2 {
		return "", errors.New("resp: short line")
	}
	return line[:len(line)-2], nil
}

func (c *Client) readInteger() (int64, error) {
	line, err := c.readLine()
	if err != nil {
		return 0, err
	}
	if len(line) < 2 {
		return 0, errors.New("resp: empty reply")
	}
	switch line[0] {
	case ':':
		return strconv.ParseInt(line[1:], 10, 64)
	case '-':
		return 0, errors.New("resp: " + line[1:])
	default:
		return 0, fmt.Errorf("resp: unexpected reply %q", line)
	}
}

// Close closes the underlying connection.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		err := c.conn.Close()
		c.conn = nil
		return err
	}
	return nil
}
