package simkit

import (
	"net"
	"sync"
	"time"
)

// Gate stands between a simulated TV and the network, for tests of a TV that stops answering for
// a while. It holds until it's released, however long that is: a test decides what's before and
// what's after, not a clock.
type Gate struct {
	mu     sync.Mutex
	hold   Hold
	opened chan struct{} // closed by Release
	conns  map[*gated]bool
}

// Hold is what a Gate holds back.
type Hold int

const (
	Nothing Hold = iota
	Answers      // the TV hears and does all it's told; what it says waits
	Both         // the TV hears nothing either (it's frozen, or the network is): that waits too
)

// NewGate is an open one.
func NewGate() *Gate {
	return &Gate{opened: make(chan struct{}), conns: map[*gated]bool{}}
}

// Hold holds back what goes through from now on, connections made meanwhile too.
func (g *Gate) Hold(h Hold) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hold = h
}

// Release lets through all it held, in order, and then everything.
func (g *Gate) Release() {
	g.mu.Lock()
	g.hold = Nothing
	close(g.opened)
	g.opened = make(chan struct{})
	conns := make([]*gated, 0, len(g.conns))
	for c := range g.conns {
		conns = append(conns, c)
	}
	g.mu.Unlock()
	for _, c := range conns {
		go c.flush()
	}
}

// Drop ends every connection there is, as a TV that lost the network does. It returns how many.
func (g *Gate) Drop() int {
	g.mu.Lock()
	conns := make([]*gated, 0, len(g.conns))
	for c := range g.conns {
		conns = append(conns, c)
	}
	g.mu.Unlock()
	for _, c := range conns {
		c.end()
	}
	return len(conns)
}

// Open is how many connections there are.
func (g *Gate) Open() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.conns)
}

func (g *Gate) state() (Hold, chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hold, g.opened
}

// Listener is l with its connections behind the gate. A nil Gate's is l itself.
func (g *Gate) Listener(l net.Listener) net.Listener {
	if g == nil {
		return l
	}
	return gateListener{l, g}
}

type gateListener struct {
	net.Listener
	g *Gate
}

func (l gateListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	out := &gated{Conn: c, g: l.g, gone: make(chan struct{})}
	l.g.mu.Lock()
	l.g.conns[out] = true
	l.g.mu.Unlock()
	return out, nil
}

type gated struct {
	net.Conn
	g      *Gate
	mu     sync.Mutex
	held   []byte // said, and not let through yet
	closed bool   // the TV has closed it; it ends once what's held is through
	gone   chan struct{}
	once   sync.Once
}

func (c *gated) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	for {
		h, opened := c.g.state()
		if h != Both {
			return n, err
		}
		select {
		case <-opened:
		case <-c.gone:
			return 0, net.ErrClosed
		}
	}
}

func (c *gated) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if h, _ := c.g.state(); h != Nothing || len(c.held) > 0 {
		c.held = append(c.held, b...)
		return len(b), nil
	}
	return c.Conn.Write(b)
}

func (c *gated) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.held) > 0 {
		c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		c.Conn.Write(c.held)
		c.Conn.SetWriteDeadline(time.Time{})
		c.held = nil
	}
	if c.closed {
		c.end()
	}
}

func (c *gated) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if h, _ := c.g.state(); h != Nothing || len(c.held) > 0 {
		c.Conn.SetReadDeadline(time.Unix(1, 0))
		return nil
	}
	return c.end()
}

func (c *gated) end() (err error) {
	c.once.Do(func() {
		close(c.gone)
		err = c.Conn.Close()
		c.g.mu.Lock()
		delete(c.g.conns, c)
		c.g.mu.Unlock()
	})
	return err
}
