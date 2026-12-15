// Package dbus is a small D-Bus client on the standard library: it connects to a bus (the
// session's), owns names, calls methods, answers the calls made to it and sends and gets
// signals. It's what the media keys need (internal/mpris), no more: no file descriptors, no
// introspection of others, unix sockets only, and only the EXTERNAL way of logging in.
package dbus

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The bus itself.
const (
	BusName      = "org.freedesktop.DBus"
	BusPath      = ObjectPath("/org/freedesktop/DBus")
	BusInterface = "org.freedesktop.DBus"
)

// RequestName's flags, and its answers.
const (
	NameAllowReplacement = 0x1
	NameReplaceExisting  = 0x2
	NameDoNotQueue       = 0x4

	NamePrimaryOwner = 1
	NameInQueue      = 2
	NameExists       = 3
	NameAlreadyOwner = 4
)

// Conn is a connection to a bus.
type Conn struct {
	nc   net.Conn
	r    *bufio.Reader
	name string // the bus's name for us

	wsem   chan struct{} // held while a message is written; a channel, so a call can stop waiting
	serial atomic.Uint32

	mu          sync.Mutex
	calls       map[uint32]chan *Message
	queue       []queued // calls and signals for handle, in order
	queuedBytes int      // their size
	more        *sync.Cond
	handle      func(*Message)
	err         error
	werr        error // why a write ended the connection
	done        chan struct{}
	closing     bool

	// What may wait for handle: past either, what comes is dropped. (The reader goes on
	// reading, for the answers to calls, so the bus's own limits don't hold the queue back.)
	maxQueued, maxQueuedBytes int
}

// queued is a message waiting for handle, and its size.
type queued struct {
	m    *Message
	size int
}

// The most calls and signals that wait for a handler, and the most bytes they may be. A
// handler that far behind is stuck; what comes then is dropped (a call isn't answered).
const (
	maxQueued      = 1024
	maxQueuedBytes = 32 << 20
)

// writeTimeout is how long a message may take to be written, at most: a bus that takes none of
// it for that long is stuck, and the connection ends.
const writeTimeout = 30 * time.Second

// SessionAddress is the session bus's address: $DBUS_SESSION_BUS_ADDRESS, else
// $XDG_RUNTIME_DIR/bus, where systemd's user session puts it.
func SessionAddress() (string, error) {
	if a := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); a != "" {
		return a, nil
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		path := filepath.Join(dir, "bus")
		if _, err := os.Stat(path); err == nil {
			return "unix:path=" + escapeValue(path), nil
		}
	}
	return "", errors.New("there's no session bus: DBUS_SESSION_BUS_ADDRESS isn't set, and $XDG_RUNTIME_DIR/bus isn't there")
}

// escapeValue is s as a value in a D-Bus address: every byte but [-0-9A-Za-z_/.\\*] as %xx.
func escapeValue(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if c == '-' || c == '_' || c == '/' || c == '.' || c == '\\' || c == '*' ||
			c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02x", c)
		}
	}
	return b.String()
}

// Session connects to the session bus.
func Session() (*Conn, error) {
	addr, err := SessionAddress()
	if err != nil {
		return nil, err
	}
	return Dial(addr)
}

// Dial connects to the bus at a D-Bus address (unix:path=... or unix:abstract=..., or a
// list of them separated by ;, tried in order), logs in and says hello.
func Dial(address string) (*Conn, error) {
	var errs []error
	for _, a := range strings.Split(address, ";") {
		if a == "" {
			continue
		}
		nc, err := dialOne(a)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		c, err := start(nc)
		if err != nil {
			nc.Close()
			errs = append(errs, err)
			continue
		}
		return c, nil
	}
	if len(errs) == 0 {
		return nil, fmt.Errorf("dbus: no address in %q", address)
	}
	return nil, errors.Join(errs...)
}

func dialOne(a string) (net.Conn, error) {
	kind, rest, ok := strings.Cut(a, ":")
	if !ok || kind != "unix" {
		return nil, fmt.Errorf("dbus: %q: only unix: addresses are supported", a)
	}
	keys := map[string]string{}
	for _, kv := range strings.Split(rest, ",") {
		k, v, _ := strings.Cut(kv, "=")
		val, err := url.PathUnescape(v)
		if err != nil {
			return nil, fmt.Errorf("dbus: %q: %v", a, err)
		}
		keys[k] = val
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	switch {
	case keys["path"] != "":
		return d.Dial("unix", keys["path"])
	case keys["abstract"] != "":
		return d.Dial("unix", "@"+keys["abstract"])
	}
	return nil, fmt.Errorf("dbus: %q: no path= or abstract=", a)
}

// start logs in (EXTERNAL: this process's user), starts reading and says Hello.
func start(nc net.Conn) (*Conn, error) {
	nc.SetDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(nc)
	uid := strconv.Itoa(os.Getuid())
	if _, err := fmt.Fprintf(nc, "\x00AUTH EXTERNAL %x\r\n", uid); err != nil {
		return nil, err
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("dbus: logging in: %w", err)
	}
	if !strings.HasPrefix(line, "OK ") {
		return nil, fmt.Errorf("dbus: the bus refused us: %s", strings.TrimSpace(line))
	}
	if _, err := io.WriteString(nc, "BEGIN\r\n"); err != nil {
		return nil, err
	}
	nc.SetDeadline(time.Time{})
	c := &Conn{nc: nc, r: r, wsem: make(chan struct{}, 1), calls: map[uint32]chan *Message{}, done: make(chan struct{}),
		maxQueued: maxQueued, maxQueuedBytes: maxQueuedBytes}
	c.more = sync.NewCond(&c.mu)
	go c.read()
	go c.dispatch()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	body, err := c.Call(ctx, BusName, BusPath, BusInterface, "Hello", "")
	if err != nil {
		c.Close()
		return nil, err
	}
	name, ok := uniqueName(body)
	if !ok {
		c.Close()
		return nil, fmt.Errorf("dbus: Hello's answer wasn't a unique name: %#v", body)
	}
	c.name = name
	return c, nil
}

// Name is the bus's unique name for this connection (":1.42").
func (c *Conn) Name() string { return c.name }

// Handle sets what's done with the calls made to this connection and the signals it gets,
// one at a time, in order. Until it's set, calls are answered with an error and signals are
// dropped. f may make calls of its own. While f is busy, what comes waits for it, up to 1024
// messages or 32 MiB; past that it's dropped (and such a call gets no answer).
func (c *Conn) Handle(f func(*Message)) {
	c.mu.Lock()
	c.handle = f
	c.mu.Unlock()
}

// Done is closed once the connection has ended; Err then says why.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err is why the connection ended (nil while it hasn't).
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection.
func (c *Conn) Close() error {
	c.mu.Lock()
	c.closing = true
	c.mu.Unlock()
	return c.nc.Close()
}

func (c *Conn) read() {
	var err error
	for {
		var m *Message
		var size int
		if m, size, err = readSized(c.r); err != nil {
			break
		}
		c.mu.Lock()
		switch m.Type {
		case TypeReturn, TypeError:
			if ch, ok := c.calls[m.ReplySerial]; ok {
				delete(c.calls, m.ReplySerial)
				ch <- m
			}
		case TypeCall, TypeSignal:
			// One always fits, whatever its size
			if len(c.queue) > 0 && (len(c.queue) >= c.maxQueued || c.queuedBytes+size > c.maxQueuedBytes) {
				break
			}
			c.queue = append(c.queue, queued{m, size})
			c.queuedBytes += size
			c.more.Signal()
		}
		c.mu.Unlock()
	}
	c.mu.Lock()
	if c.closing {
		err = net.ErrClosed
	} else if c.werr != nil {
		err = c.werr
	} else if errors.Is(err, io.EOF) {
		err = errors.New("dbus: the bus closed the connection")
	}
	c.err = err
	for serial, ch := range c.calls {
		delete(c.calls, serial)
		close(ch)
	}
	close(c.done)
	c.more.Broadcast()
	c.mu.Unlock()
	c.nc.Close()
}

func (c *Conn) dispatch() {
	for {
		c.mu.Lock()
		for len(c.queue) == 0 && c.err == nil {
			c.more.Wait()
		}
		if len(c.queue) == 0 {
			c.mu.Unlock()
			return
		}
		m := c.queue[0].m
		c.queuedBytes -= c.queue[0].size
		c.queue[0] = queued{} // handled, it's let go
		if c.queue = c.queue[1:]; len(c.queue) == 0 {
			c.queue = nil // and so is the array, once all of it has been
		}
		f := c.handle
		c.mu.Unlock()
		switch {
		case f != nil:
			f(m)
		case m.Type == TypeCall:
			c.ReplyError(m, "org.freedesktop.DBus.Error.UnknownObject", "nothing is here yet")
		}
	}
}

// Send sends a message as it is, but for its serial, which it's given; that serial. A message
// the bus takes none of in 30 s ends the connection.
func (c *Conn) Send(m *Message) (uint32, error) {
	return c.send(context.Background(), m, nil)
}

// send sends m, for as long as ctx lasts (and 30 s at most); reply, if it's given, gets the
// answer.
func (c *Conn) send(ctx context.Context, m *Message, reply chan *Message) (uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	select {
	case c.wsem <- struct{}{}:
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-c.done:
		return 0, c.Err()
	}
	defer func() { <-c.wsem }()
	m.Serial = c.serial.Add(1)
	b, err := m.marshal()
	if err != nil {
		return 0, err
	}
	if reply != nil {
		c.mu.Lock()
		if c.err != nil {
			c.mu.Unlock()
			return 0, c.err
		}
		c.calls[m.Serial] = reply
		c.mu.Unlock()
	}
	if err := c.write(ctx, b); err != nil {
		if reply != nil {
			c.mu.Lock()
			delete(c.calls, m.Serial)
			c.mu.Unlock()
		}
		return 0, err
	}
	return m.Serial, nil
}

// write writes a message, until ctx ends or 30 s pass. If any of it was written and not all,
// what follows couldn't be read: the connection ends.
func (c *Conn) write(ctx context.Context, b []byte) error {
	deadline := time.Now().Add(writeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	c.nc.SetWriteDeadline(deadline)
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		c.nc.SetWriteDeadline(time.Now())
		close(interrupted)
	})
	n, err := c.nc.Write(b)
	if !stop() {
		<-interrupted // (so it can't cut short the next message's write)
	}
	switch {
	case err == nil:
		return nil
	case n == 0 && ctx.Err() != nil: // none of it went: the connection is as it was
		return ctx.Err()
	}
	c.mu.Lock()
	if c.werr == nil {
		c.werr = fmt.Errorf("dbus: writing to the bus: %w", err)
	}
	c.mu.Unlock()
	c.nc.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Call calls a method and waits for its answer: what it returned, or its error (an *Error
// when it answered with one). ctx bounds all of it, the wait to write the call included.
func (c *Conn) Call(ctx context.Context, dest string, path ObjectPath, iface, member string, sig Signature, args ...any) ([]any, error) {
	reply := make(chan *Message, 1)
	m := &Message{Type: TypeCall, Destination: dest, Path: path, Interface: iface, Member: member, Signature: sig, Body: args}
	serial, err := c.send(ctx, m, reply)
	if err != nil {
		return nil, err
	}
	select {
	case r, ok := <-reply:
		if !ok {
			return nil, c.Err()
		}
		if r.Type == TypeError {
			return nil, asError(r)
		}
		return r.Body, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.calls, serial)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

// Emit sends a signal.
func (c *Conn) Emit(path ObjectPath, iface, member string, sig Signature, args ...any) error {
	_, err := c.Send(&Message{Type: TypeSignal, Path: path, Interface: iface, Member: member, Signature: sig, Body: args})
	return err
}

// Reply answers a call, unless it asked for no answer.
func (c *Conn) Reply(call *Message, sig Signature, args ...any) error {
	if call.Flags&FlagNoReply != 0 {
		return nil
	}
	_, err := c.Send(&Message{Type: TypeReturn, ReplySerial: call.Serial, Destination: call.Sender, Signature: sig, Body: args})
	return err
}

// ReplyError answers a call with an error, unless it asked for no answer.
func (c *Conn) ReplyError(call *Message, name, text string) error {
	if call.Flags&FlagNoReply != 0 {
		return nil
	}
	_, err := c.Send(&Message{Type: TypeError, ReplySerial: call.Serial, Destination: call.Sender, ErrorName: name,
		Signature: "s", Body: []any{text}})
	return err
}

// bus calls one of the bus's own methods.
func (c *Conn) bus(ctx context.Context, member string, sig Signature, args ...any) ([]any, error) {
	return c.Call(ctx, BusName, BusPath, BusInterface, member, sig, args...)
}

// RequestName asks for a name: NamePrimaryOwner, NameInQueue, NameExists or NameAlreadyOwner.
func (c *Conn) RequestName(ctx context.Context, name string, flags uint32) (uint32, error) {
	body, err := c.bus(ctx, "RequestName", "su", name, flags)
	if err != nil {
		return 0, err
	}
	if n, ok := one[uint32](body); ok {
		return n, nil
	}
	return 0, errors.New("dbus: RequestName's answer wasn't a number")
}

// ReleaseName gives a name up.
func (c *Conn) ReleaseName(ctx context.Context, name string) error {
	_, err := c.bus(ctx, "ReleaseName", "s", name)
	return err
}

// AddMatch has the bus send this connection the signals a match rule describes.
func (c *Conn) AddMatch(ctx context.Context, rule string) error {
	_, err := c.bus(ctx, "AddMatch", "s", rule)
	return err
}

// NameOwner is the unique name that owns name, "" when nobody does.
func (c *Conn) NameOwner(ctx context.Context, name string) (string, error) {
	body, err := c.bus(ctx, "GetNameOwner", "s", name)
	var e *Error
	if errors.As(err, &e) && e.Name == "org.freedesktop.DBus.Error.NameHasNoOwner" {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if s, ok := uniqueName(body); ok {
		return s, nil
	}
	return "", fmt.Errorf("dbus: GetNameOwner's answer wasn't a unique name: %#v", body)
}

// uniqueName is the one value of a bus's answer, if it's a unique name (":1.42").
func uniqueName(body []any) (string, bool) {
	s, ok := one[string](body)
	return s, ok && len(s) > 1 && s[0] == ':'
}

func one[T any](body []any) (T, bool) {
	var zero T
	if len(body) != 1 {
		return zero, false
	}
	v, ok := body[0].(T)
	return v, ok
}
