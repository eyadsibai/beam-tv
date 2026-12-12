package castv2

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"
)

// The namespaces: urn:x-cast:com.google.cast.<name>, and YouTube's own.
const (
	NSConnection = "urn:x-cast:com.google.cast.tp.connection"
	NSHeartbeat  = "urn:x-cast:com.google.cast.tp.heartbeat"
	NSReceiver   = "urn:x-cast:com.google.cast.receiver"
	NSMedia      = "urn:x-cast:com.google.cast.media"
	NSMDX        = "urn:x-cast:com.google.youtube.mdx"
)

// Platform is the device itself, as a destination; Sender is Beam, as the source.
const (
	Platform = "receiver-0"
	Sender   = "sender-0"
)

// CastPort is the device's CASTV2 port (tests change it).
var CastPort = 8009

// The timeouts, as chromecast.py's: to connect and get the device's first status, and
// for each request's answer. Heartbeat is how often Beam pings, and Silence how long the
// device may say nothing (no PONG either) before the connection counts as lost
// (pychromecast's TIMEOUT_TIME). Tests change them.
var (
	ConnectTimeout = 10 * time.Second
	RequestTimeout = 15 * time.Second
	Heartbeat      = 5 * time.Second
	Silence        = 30 * time.Second
)

// ErrClosed is a connection that's gone: closed by Close, by the device, or lost.
var ErrClosed = errors.New("the connection to the Cast device is closed")

// TimeoutError is a request the device didn't answer in time.
type TimeoutError struct{ After time.Duration }

func (e TimeoutError) Error() string { return fmt.Sprintf("no answer in %v", e.After) }

// Timeout makes it a net.Error-style timeout.
func (e TimeoutError) Timeout() bool { return true }

// Payload is a message's JSON payload, as a map.
type Payload = map[string]any

// Type is a payload's "type" ("" when it has none).
func Type(p Payload) string {
	s, _ := p["type"].(string)
	return s
}

// A waiter is a goroutine waiting for a message that match picks.
type waiter struct {
	match func(Message, Payload) bool
	got   chan Payload
}

// Conn is a connection to a Cast device: a TLS connection to its port 8009, with a
// virtual connection to the device ("receiver-0") from the start, and one to each app's
// transport once something is sent to it. A goroutine reads it: it answers the device's
// PINGs, keeps the latest receiver status and each transport's media status, and hands
// each request its answer. Another pings the device, and closes the connection when it
// has said nothing for Silence.
type Conn struct {
	host string
	tls  net.Conn

	wmu sync.Mutex // one frame written at a time

	mu        sync.Mutex
	nextID    int
	waiters   []*waiter
	connected map[string]bool         // the destinations a CONNECT went to
	receiver  *ReceiverStatus         // the latest RECEIVER_STATUS, nil until the first
	media     map[string]*MediaStatus // by transport
	lastHeard time.Time
	err       error // why it closed, once it has

	done      chan struct{}
	closeOnce sync.Once

	// The timings as they were at Dial (tests change the package's)
	request, heartbeat, silence time.Duration
}

// Dial connects to the Cast device at host and waits for its first receiver status,
// within ConnectTimeout (and ctx). TLS is 1.2 or newer, and the device's certificate isn't
// checked: it's the device's own, made for no name or address (pychromecast and every
// sender skip it too; device authentication is only needed to be a receiver).
func Dial(ctx context.Context, host string) (*Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, ConnectTimeout)
	defer cancel()
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}
	raw, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(CastPort)))
	if err != nil {
		return nil, err
	}
	c := &Conn{host: host, tls: raw, connected: map[string]bool{}, media: map[string]*MediaStatus{},
		lastHeard: time.Now(), done: make(chan struct{}), request: RequestTimeout, heartbeat: Heartbeat, silence: Silence}
	go c.read()
	go c.beat()
	if err := c.connectTo(Platform); err != nil {
		c.Close()
		return nil, err
	}
	if _, err := c.Request(ctx, Platform, NSReceiver, Payload{"type": "GET_STATUS"}); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Host is the device's address, as dialled.
func (c *Conn) Host() string { return c.host }

// Done is closed once the connection is.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err is why the connection closed, nil while it's open.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// connectMessage is the CONNECT a virtual connection starts with, shaped as pychromecast's.
func connectMessage() Payload {
	return Payload{"type": "CONNECT", "origin": Payload{}, "userAgent": "Beam",
		"senderInfo": Payload{"sdkType": 2, "version": "15.605.1.3", "browserVersion": "44.0.2403.30",
			"platform": 4, "systemVersion": "Macintosh; Intel Mac OS X10_10_3", "connectionType": 1}}
}

// connectTo opens the virtual connection to dest, once.
func (c *Conn) connectTo(dest string) error {
	c.mu.Lock()
	if c.connected[dest] {
		c.mu.Unlock()
		return nil
	}
	c.connected[dest] = true
	c.mu.Unlock()
	return c.write(dest, NSConnection, connectMessage())
}

// write sends one message to dest, the payload as JSON.
func (c *Conn) write(dest, ns string, payload Payload) error {
	text, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	frame, err := Message{Source: Sender, Dest: dest, Namespace: ns, Payload: string(text)}.Frame()
	if err != nil {
		return err
	}
	select {
	case <-c.done:
		return c.closedErr()
	default:
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.tls.SetWriteDeadline(time.Now().Add(c.request))
	if _, err := c.tls.Write(frame); err != nil {
		c.shut(err)
		return c.closedErr()
	}
	return nil
}

// Send sends payload to dest in namespace ns, opening the virtual connection to dest
// first, without waiting for an answer.
func (c *Conn) Send(dest, ns string, payload Payload) error {
	if err := c.connectTo(dest); err != nil {
		return err
	}
	return c.write(dest, ns, payload)
}

// Request sends payload to dest in namespace ns with the next requestId, and returns the
// device's answer to it (any message carrying that requestId, a refusal too). It waits
// RequestTimeout at most (and for ctx): then a TimeoutError. A connection that closes
// first is ErrClosed.
func (c *Conn) Request(ctx context.Context, dest, ns string, payload Payload) (Payload, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	p := make(Payload, len(payload)+1)
	for k, v := range payload {
		p[k] = v
	}
	p["requestId"] = id
	return c.await(ctx, c.request, func(_ Message, got Payload) bool { return requestID(got) == id },
		func() error { return c.Send(dest, ns, p) })
}

// Await waits up to wait (and for ctx) for a message match picks, after send (if any)
// has sent what it answers: its payload. Not in time is a TimeoutError, a connection that
// closes first ErrClosed.
func (c *Conn) Await(ctx context.Context, wait time.Duration, match func(Message, Payload) bool, send func() error) (Payload, error) {
	return c.await(ctx, wait, match, send)
}

func (c *Conn) await(ctx context.Context, wait time.Duration, match func(Message, Payload) bool, send func() error) (Payload, error) {
	w := &waiter{match: match, got: make(chan Payload, 1)}
	c.mu.Lock()
	c.waiters = append(c.waiters, w)
	c.mu.Unlock()
	defer c.drop(w)
	if send != nil {
		if err := send(); err != nil {
			return nil, err
		}
	}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait {
		wait = max(0, time.Until(dl).Round(time.Millisecond))
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case p := <-w.got:
		return p, nil
	case <-timer.C:
		return nil, TimeoutError{wait}
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, TimeoutError{wait}
		}
		return nil, ctx.Err()
	case <-c.done:
		return nil, c.closedErr()
	}
}

func (c *Conn) drop(w *waiter) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, x := range c.waiters {
		if x == w {
			c.waiters = append(c.waiters[:i], c.waiters[i+1:]...)
			return
		}
	}
}

// requestID is a payload's requestId, 0 when it has none (an update the device sent of
// its own accord).
func requestID(p Payload) int {
	switch v := p["requestId"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// read reads the device's messages until the connection ends.
func (c *Conn) read() {
	for {
		m, err := ReadFrame(c.tls)
		if err != nil && !errors.Is(err, errMessage) {
			c.shut(err)
			return
		}
		if err != nil {
			continue // a whole frame with a message that doesn't decode is skipped: not a sign of life
		}
		c.mu.Lock()
		c.lastHeard = time.Now()
		c.mu.Unlock()
		c.handle(m)
	}
}

// handle takes one message from the device.
func (c *Conn) handle(m Message) {
	if m.PayloadType != String {
		return
	}
	var p Payload
	if err := json.Unmarshal([]byte(m.Payload), &p); err != nil || p == nil {
		return
	}
	switch m.Namespace {
	case NSHeartbeat:
		if Type(p) == "PING" {
			c.write(m.Source, NSHeartbeat, Payload{"type": "PONG"})
		}
		return
	case NSConnection:
		if Type(p) == "CLOSE" {
			if m.Source == Platform {
				c.shut(ErrClosed) // the device hung up
				return
			}
			c.mu.Lock()
			delete(c.connected, m.Source) // the app went: CONNECT again to reach its next one
			c.mu.Unlock()
		}
		return
	case NSReceiver:
		if Type(p) == "RECEIVER_STATUS" {
			st := parseReceiverStatus(p)
			c.mu.Lock()
			c.receiver = &st
			c.mu.Unlock()
		}
	case NSMedia:
		if Type(p) == "MEDIA_STATUS" {
			c.mu.Lock()
			ms := c.media[m.Source]
			if ms == nil {
				ms = &MediaStatus{}
				c.media[m.Source] = ms
			}
			ms.update(p)
			c.mu.Unlock()
		}
	}
	c.mu.Lock()
	var to *waiter
	for _, w := range c.waiters {
		if w.match(m, p) {
			to = w
			break
		}
	}
	c.mu.Unlock()
	if to != nil {
		select {
		case to.got <- p:
		default: // answered already
		}
	}
}

// beat pings the device every Heartbeat, and closes the connection when it has said
// nothing for Silence.
func (c *Conn) beat() {
	t := time.NewTicker(c.heartbeat)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
		}
		c.mu.Lock()
		quiet := time.Since(c.lastHeard)
		c.mu.Unlock()
		if quiet > c.silence {
			c.shut(TimeoutError{c.silence})
			return
		}
		c.write(Platform, NSHeartbeat, Payload{"type": "PING"})
	}
}

// shut ends the connection for err (the first reason given stays).
func (c *Conn) shut(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		close(c.done)
		c.tls.Close()
	})
}

func (c *Conn) closedErr() error {
	if err := c.Err(); err != nil && !errors.Is(err, ErrClosed) {
		return fmt.Errorf("%w (%v)", ErrClosed, err)
	}
	return ErrClosed
}

// Close says goodbye on each virtual connection (CLOSE, as pychromecast does) and closes
// the connection.
func (c *Conn) Close() error {
	select {
	case <-c.done:
		return nil
	default:
	}
	c.mu.Lock()
	var dests []string
	for d := range c.connected {
		if d != Platform {
			dests = append(dests, d)
		}
	}
	had := c.connected[Platform]
	c.mu.Unlock()
	if had {
		dests = append(dests, Platform)
	}
	for _, d := range dests {
		if c.write(d, NSConnection, Payload{"type": "CLOSE"}) != nil {
			break
		}
	}
	c.shut(ErrClosed)
	return nil
}
