package castv2

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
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

// NoStatusError is a device that Dial connected to, and that didn't say its status: it may
// be busy, or starting, and answer later, unlike one that can't be connected to.
type NoStatusError struct{ Err error }

func (e NoStatusError) Error() string { return e.Err.Error() }
func (e NoStatusError) Unwrap() error { return e.Err }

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

	// Held while sending: one frame at a time, and a first message's CONNECT right before
	// it. A channel, so that waiting for it ends with the caller's context.
	sending chan struct{}

	mu        sync.Mutex
	nextID    int
	waiters   []*waiter
	connected map[string]bool         // the destinations a CONNECT went to
	receiver  *ReceiverStatus         // the latest RECEIVER_STATUS, nil until the first
	media     map[string]*MediaStatus // by transport
	following bool                    // Follow was asked for
	followed  string                  // the app it last followed: its transport and session
	refollow  time.Time               // when it last asked again for an app that closed
	asking    bool                    // that it's about to ask again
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
	raw, err := netdial.DialTLS(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(CastPort)),
		&tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
	if err != nil {
		return nil, err
	}
	c := newConn(host, raw)
	go c.read()
	go c.beat()
	// A device that refuses to say its status isn't connected to: nothing is known of it
	if _, err := c.GetStatus(ctx); err != nil {
		c.Close()
		return nil, NoStatusError{err}
	}
	return c, nil
}

func newConn(host string, raw net.Conn) *Conn {
	return &Conn{host: host, tls: raw, sending: make(chan struct{}, 1), connected: map[string]bool{},
		media: map[string]*MediaStatus{}, lastHeard: time.Now(), done: make(chan struct{}),
		request: RequestTimeout, heartbeat: Heartbeat, silence: Silence}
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

// frame is one message to dest as it goes on the wire, the payload as JSON.
func frame(dest, ns string, payload Payload) ([]byte, error) {
	text, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return Message{Source: Sender, Dest: dest, Namespace: ns, Payload: string(text)}.Frame()
}

// Send sends payload to dest in namespace ns, opening the virtual connection to dest
// first, without waiting for an answer. Nothing is sent once ctx is done: its error.
func (c *Conn) Send(ctx context.Context, dest, ns string, payload Payload) error {
	return c.send(ctx, dest, ns, payload, true)
}

// write sends one message to dest as it is, with no virtual connection opened for it.
func (c *Conn) write(dest, ns string, payload Payload) error {
	return c.send(context.Background(), dest, ns, payload, false)
}

// send sends one message to dest, after a CONNECT when open is set and dest has had none.
// Both go with nothing in between, so another message to dest can't overtake the CONNECT.
// ctx limits only the wait for its turn: once that has come, what it sends goes out whole,
// each write within the connection's own request timeout, however little time ctx has left
// (cutting a frame short would end the connection, and every other request on it).
func (c *Conn) send(ctx context.Context, dest, ns string, payload Payload, open bool) error {
	data, err := frame(dest, ns, payload)
	if err != nil {
		return err
	}
	select {
	case c.sending <- struct{}{}:
		defer func() { <-c.sending }()
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.closedErr()
	}
	// Its turn may have come together with either of these
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-c.done:
		return c.closedErr()
	default:
	}
	if open {
		// Built before it's noted: a dest too long for it is never taken as connected to
		hello, err := frame(dest, NSConnection, connectMessage())
		if err != nil {
			return err
		}
		if c.opening(dest) {
			if err := c.put(hello); err != nil {
				return err
			}
		}
	}
	return c.put(data)
}

// opening says whether dest still needs its CONNECT, and notes that it's getting it. Only
// the sender whose turn it is asks, so nobody sends to dest on the strength of the note
// before the CONNECT is out. It's noted before, not after, for an app's CLOSE that comes
// right after the CONNECT to take it away again (handle).
func (c *Conn) opening(dest string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.connected[dest] {
		return false
	}
	c.connected[dest] = true
	return true
}

// put writes one frame, within the request timeout. A write that fails ends the connection:
// the rest of its frame can't follow later, and TLS takes no more writes after one that
// timed out.
func (c *Conn) put(data []byte) error {
	c.tls.SetWriteDeadline(time.Now().Add(c.request))
	if _, err := c.tls.Write(data); err != nil {
		c.shut(err)
		return c.closedErr()
	}
	return nil
}

// newID is the next requestId.
func (c *Conn) newID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	return c.nextID
}

// Request sends payload to dest in namespace ns with the next requestId, and returns the
// device's answer to it (any message carrying that requestId, a refusal too). It waits
// RequestTimeout at most (and for ctx): then a TimeoutError. A connection that closes
// first is ErrClosed.
func (c *Conn) Request(ctx context.Context, dest, ns string, payload Payload) (Payload, error) {
	id := c.newID()
	p := make(Payload, len(payload)+1)
	for k, v := range payload {
		p[k] = v
	}
	p["requestId"] = id
	return c.Await(ctx, c.request, func(_ Message, got Payload) bool { return requestID(got) == id },
		func(ctx context.Context) error { return c.Send(ctx, dest, ns, p) })
}

// Await waits up to wait (and for ctx) for a message match picks, after send (if any)
// has sent what it answers: its payload. send gets a context that ends with the wait, for
// Send (which still finishes a message it has begun to send). Not in time is a
// TimeoutError, a connection that closes first ErrClosed. With ctx done already, nothing
// is sent.
func (c *Conn) Await(ctx context.Context, wait time.Duration, match func(Message, Payload) bool, send func(context.Context) error) (Payload, error) {
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait {
		wait = max(0, time.Until(dl).Round(time.Millisecond))
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ended := func(err error) error {
		if errors.Is(err, context.DeadlineExceeded) {
			return TimeoutError{wait}
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return nil, ended(err)
	}
	// Waiting from before it's sent: a fast answer isn't missed
	w := &waiter{match: match, got: make(chan Payload, 1)}
	c.mu.Lock()
	c.waiters = append(c.waiters, w)
	c.mu.Unlock()
	defer c.drop(w)
	var err error
	if send != nil {
		err = ended(send(ctx))
	}
	if err == nil {
		select {
		case p := <-w.got:
			return p, nil
		case <-ctx.Done():
			err = ended(ctx.Err())
		case <-c.done:
			err = c.closedErr()
		}
	}
	select {
	case p := <-w.got: // it came all the same, just before
		return p, nil
	default:
		return nil, err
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
	n, _ := number(p["requestId"])
	return int(n.Value)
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

// parsePayload is a message's JSON payload, its numbers as they were written (json.Number),
// nil when it isn't an object.
func parsePayload(text string) Payload {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var p Payload
	if err := d.Decode(&p); err != nil {
		return nil
	}
	if _, err := d.Token(); err != io.EOF { // something after it
		return nil
	}
	return p
}

// handle takes one message from the device.
func (c *Conn) handle(m Message) {
	if m.PayloadType != String {
		return
	}
	p := parsePayload(m.Payload)
	if p == nil {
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
			delete(c.media, m.Source)
			again := c.following && c.receiver != nil && c.receiver.TransportID == m.Source
			c.mu.Unlock()
			if again {
				c.followAgain()
			}
		}
		return
	case NSReceiver:
		if Type(p) == "RECEIVER_STATUS" {
			st := parseReceiverStatus(p)
			c.mu.Lock()
			old := c.receiver
			c.receiver = &st
			// Another app, or the same one started again: what the last one said is over
			if old != nil && (old.TransportID != st.TransportID || old.SessionID != st.SessionID) {
				delete(c.connected, old.TransportID)
				delete(c.media, old.TransportID)
			}
			c.mu.Unlock()
			defer c.follow(st) // once whoever waits for this has it: follow sends
		}
	case NSMedia:
		if Type(p) == "MEDIA_STATUS" {
			c.mu.Lock()
			ms := c.media[m.Source]
			if ms == nil {
				ms = &MediaStatus{PlaybackRate: 1}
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
// RemoteAddr identifies the device this Cast connection reached.
func (c *Conn) RemoteAddr() net.Addr {
	if c.tls == nil {
		return nil
	}
	return c.tls.RemoteAddr()
}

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
