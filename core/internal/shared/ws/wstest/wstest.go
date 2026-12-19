// Package wstest is a WebSocket server for tests: each text message a client sends goes
// to a function, which may answer with frames of its own.
package wstest

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The frame opcodes a test sends or sees.
const (
	OpCont  = 0x0
	OpText  = 0x1
	OpClose = 0x8
	OpPing  = 0x9
	OpPong  = 0xA
)

// Server is the test server. Stall is how many handshakes to take and never answer. Deaf
// answers the handshake and then reads nothing more, as a TV that has stopped listening:
// once the socket's buffers fill, the client's writes block.
type Server struct {
	*httptest.Server
	mu     sync.Mutex
	got    []string
	onText func(c *Conn, text string)
	onOpen func(c *Conn, r *http.Request)
	Stall  int
	Deaf   bool
	quit   chan struct{}
}

// Conn is the server's end of one connection.
type Conn struct {
	conn net.Conn
	mu   sync.Mutex
	done chan struct{}
}

// Done closes when the server has finished this connection, including its close handshake.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Frame sends one frame (unmasked, as a server does).
func (c *Conn) Frame(op byte, fin bool, payload []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := op
	if fin {
		b |= 0x80
	}
	hdr := []byte{b}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	c.conn.Write(append(hdr, payload...))
}

// Text sends one text message.
func (c *Conn) Text(s string) { c.Frame(OpText, true, []byte(s)) }

// readFrame reads one frame a client sent (masked).
func readFrame(br *bufio.Reader) (op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(br, h[:]); err != nil {
		return
	}
	op = h[0] & 0x0f
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(br, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(br, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	var mask [4]byte
	if h[1]&0x80 != 0 {
		if _, err = io.ReadFull(br, mask[:]); err != nil {
			return
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(br, payload); err != nil {
		return
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return
}

// handler is the server's handler.
func (s *Server) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		stall := s.Stall > 0
		if stall {
			s.Stall--
		}
		s.mu.Unlock()
		conn, brw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		if stall {
			io.Copy(io.Discard, conn) // until the client gives up
			return
		}
		sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n"))
		if s.Deaf {
			<-s.quit // until the test ends
			return
		}
		c := &Conn{conn: conn, done: make(chan struct{})}
		defer close(c.done)
		if s.onOpen != nil {
			s.onOpen(c, r)
		}
		for {
			op, payload, err := readFrame(brw.Reader)
			if err != nil {
				return
			}
			switch op {
			case OpText:
				s.mu.Lock()
				s.got = append(s.got, string(payload))
				s.mu.Unlock()
				if s.onText != nil {
					s.onText(c, string(payload))
				}
			case OpClose:
				c.Frame(OpClose, true, payload)
				return
			case OpPing:
				s.mu.Lock()
				s.got = append(s.got, "ping:"+string(payload))
				s.mu.Unlock()
			case OpPong:
				s.mu.Lock()
				s.got = append(s.got, "pong:"+string(payload))
				s.mu.Unlock()
			}
		}
	})
}

// New starts a plain (ws://) server, closed when the test ends.
func New(t testing.TB, onText func(c *Conn, text string)) *Server {
	s := &Server{onText: onText, quit: make(chan struct{})}
	s.Server = httptest.NewServer(s.handler())
	t.Cleanup(func() {
		close(s.quit)
		s.Close()
	})
	return s
}

// NewTLS starts a wss:// server, closed when the test ends.
func NewTLS(t testing.TB, onText func(c *Conn, text string)) *Server {
	s := &Server{onText: onText, quit: make(chan struct{})}
	s.Server = httptest.NewTLSServer(s.handler())
	t.Cleanup(func() {
		close(s.quit)
		s.Close()
	})
	return s
}

// Handler is a server to mount in a server of the test's own (a TLS one that serves REST
// beside it, say): its *Server (for Messages, Stall, Deaf) and the handler. open, when not
// nil, is called once each connection is in, before any message: a server that speaks
// first (a Samsung TV says whether the connection's in) does it there.
func Handler(t testing.TB, open func(c *Conn, r *http.Request), onText func(c *Conn, text string)) (*Server, http.Handler) {
	s := &Server{onText: onText, onOpen: open, quit: make(chan struct{})}
	t.Cleanup(func() { close(s.quit) })
	return s, s.handler()
}

// WSURL is the server's ws:// or wss:// address.
func (s *Server) WSURL() string { return "ws" + strings.TrimPrefix(s.URL, "http") + "/" }

// Messages is every text message received so far (and "ping:<data>" or "pong:<data>" for control frames).
func (s *Server) Messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.got...)
}
