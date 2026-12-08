// Package ami is a small Asterisk Manager Interface client: one persistent
// connection, request/response correlation by ActionID, event fan-out and
// automatic reconnect.
package ami

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Message is one AMI packet. Keys are case-sensitive as Asterisk sends them;
// repeated keys (e.g. Output in command responses) are joined with "\n".
type Message map[string]string

func (m Message) Get(k string) string { return m[k] }

type pending struct {
	ch     chan Message
	list   bool // collects events until *Complete
	events []Message
}

type Client struct {
	addr, user, secret string
	log                *slog.Logger

	mu        sync.Mutex
	conn      net.Conn
	pend      map[string]*pending
	nextID    atomic.Uint64
	connected atomic.Bool

	subMu sync.Mutex
	subs  []func(Message)
}

func New(addr, user, secret string, log *slog.Logger) *Client {
	return &Client{addr: addr, user: user, secret: secret, log: log, pend: map[string]*pending{}}
}

func (c *Client) Connected() bool { return c.connected.Load() }

// Subscribe registers fn for every event. fn must not block.
func (c *Client) Subscribe(fn func(Message)) {
	c.subMu.Lock()
	c.subs = append(c.subs, fn)
	c.subMu.Unlock()
}

// Run keeps the connection alive until ctx is cancelled.
func (c *Client) Run(ctx context.Context) {
	if c.secret == "" {
		c.log.Warn("AMI secret not configured; Asterisk control disabled")
		return
	}
	backoff := time.Second
	for ctx.Err() == nil {
		err := c.session(ctx)
		c.connected.Store(false)
		if ctx.Err() != nil {
			return
		}
		c.log.Warn("AMI connection lost", "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (c *Client) session(ctx context.Context) error {
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	r := bufio.NewReaderSize(conn, 64*1024)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	banner, err := r.ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(banner, "Asterisk Call Manager") {
		return fmt.Errorf("unexpected AMI banner")
	}
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	go func() { <-ctx.Done(); conn.Close() }()

	errc := make(chan error, 1)
	go func() { errc <- c.readLoop(r, conn) }()

	resp, err := c.Action(ctx, "Login", Message{"Username": c.user, "Secret": c.secret, "Events": "system,call,security,reporting"})
	if err != nil {
		return err
	}
	if resp["Response"] != "Success" {
		return errors.New("AMI login rejected")
	}
	c.connected.Store(true)
	c.log.Info("AMI connected", "addr", c.addr)

	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case err := <-errc:
			c.failPending()
			return err
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, err := c.Action(pctx, "Ping", nil)
			cancel()
			if err != nil {
				conn.Close()
			}
		}
	}
}

func (c *Client) failPending() {
	c.mu.Lock()
	for id, p := range c.pend {
		close(p.ch)
		delete(c.pend, id)
	}
	c.conn = nil
	c.mu.Unlock()
}

func (c *Client) readLoop(r *bufio.Reader, conn net.Conn) error {
	for {
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		msg := Message{}
		size := 0
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return err
			}
			size += len(line)
			if size > 1<<20 {
				return errors.New("AMI message too large")
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			k, v, ok := strings.Cut(line, ": ")
			if !ok {
				k, v = strings.TrimSuffix(line, ":"), ""
			}
			if prev, dup := msg[k]; dup {
				msg[k] = prev + "\n" + v
			} else {
				msg[k] = v
			}
		}
		if len(msg) == 0 {
			continue
		}
		c.dispatch(msg)
	}
}

func (c *Client) dispatch(msg Message) {
	id := msg["ActionID"]
	if id != "" {
		c.mu.Lock()
		p, ok := c.pend[id]
		if ok {
			if _, isEvent := msg["Event"]; isEvent && p.list {
				if strings.HasSuffix(msg["Event"], "Complete") {
					delete(c.pend, id)
					c.mu.Unlock()
					p.ch <- Message{"Response": "Success", "_count": strconv.Itoa(len(p.events))}
					return
				}
				if len(p.events) < 10000 {
					p.events = append(p.events, msg)
				}
				c.mu.Unlock()
				return
			}
			if _, isResp := msg["Response"]; isResp {
				if p.list && msg["Response"] == "Success" {
					c.mu.Unlock()
					return // wait for the list events and Complete
				}
				delete(c.pend, id)
				c.mu.Unlock()
				p.ch <- msg
				return
			}
		}
		c.mu.Unlock()
	}
	if _, ok := msg["Event"]; ok {
		c.subMu.Lock()
		subs := append([]func(Message){}, c.subs...)
		c.subMu.Unlock()
		for _, fn := range subs {
			fn(msg)
		}
	}
}

// ErrNotConnected is returned when Asterisk is unreachable.
var ErrNotConnected = errors.New("not connected to Asterisk")

func safeHeader(s string) bool { return !strings.ContainsAny(s, "\r\n") && len(s) < 1024 }

func (c *Client) send(action string, fields Message, list bool) (*pending, error) {
	id := strconv.FormatUint(c.nextID.Add(1), 10)
	var b strings.Builder
	b.WriteString("Action: " + action + "\r\nActionID: " + id + "\r\n")
	for k, v := range fields {
		// Never allow header injection into the AMI stream.
		if !safeHeader(k) || !safeHeader(v) || strings.Contains(k, ":") {
			return nil, fmt.Errorf("invalid AMI field")
		}
		if k == "Variable" {
			for _, vv := range strings.Split(v, "\x00") { // multiple Variable headers
				b.WriteString("Variable: " + vv + "\r\n")
			}
			continue
		}
		b.WriteString(k + ": " + v + "\r\n")
	}
	b.WriteString("\r\n")
	p := &pending{ch: make(chan Message, 1), list: list}
	c.mu.Lock()
	conn := c.conn
	if conn == nil {
		c.mu.Unlock()
		return nil, ErrNotConnected
	}
	c.pend[id] = p
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := conn.Write([]byte(b.String()))
	if err != nil {
		delete(c.pend, id)
		c.mu.Unlock()
		return nil, err
	}
	c.mu.Unlock()
	return p, nil
}

func (c *Client) wait(ctx context.Context, p *pending) (Message, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	select {
	case m, ok := <-p.ch:
		if !ok {
			return nil, ErrNotConnected
		}
		return m, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Action sends an action and waits for its response.
func (c *Client) Action(ctx context.Context, action string, fields Message) (Message, error) {
	p, err := c.send(action, fields, false)
	if err != nil {
		return nil, err
	}
	return c.wait(ctx, p)
}

// List sends an action that responds with an event list (…Complete).
func (c *Client) List(ctx context.Context, action string, fields Message) ([]Message, error) {
	p, err := c.send(action, fields, true)
	if err != nil {
		return nil, err
	}
	m, err := c.wait(ctx, p)
	if err != nil {
		return nil, err
	}
	if m["Response"] == "Error" {
		if strings.Contains(m["Message"], "No ") { // e.g. "No Contacts found"
			return nil, nil
		}
		return nil, errors.New(m["Message"])
	}
	c.mu.Lock()
	ev := p.events
	c.mu.Unlock()
	return ev, nil
}

// Command runs a CLI command and returns its output.
func (c *Client) Command(ctx context.Context, cmd string) (string, error) {
	m, err := c.Action(ctx, "Command", Message{"Command": cmd})
	if err != nil {
		return "", err
	}
	if m["Response"] == "Error" {
		return "", errors.New(m["Message"])
	}
	return m["Output"], nil
}
