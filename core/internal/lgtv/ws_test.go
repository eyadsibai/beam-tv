package lgtv

import (
	"bufio"
	"context"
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
	"time"
)

// wsServer is a WebSocket server for tests: each text message the client sends goes to
// onText, which may answer with frames of its own.
type wsServer struct {
	*httptest.Server
	mu     sync.Mutex
	got    []string
	onText func(s *serverConn, text string)
	stall  int // handshakes to take and never answer
}

type serverConn struct {
	conn net.Conn
	br   *bufio.Reader
	mu   sync.Mutex
}

func (c *serverConn) frame(op byte, fin bool, payload []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := byte(op)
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

func (c *serverConn) text(s string) { c.frame(opText, true, []byte(s)) }

func newWSServer(t *testing.T, onText func(*serverConn, string)) *wsServer {
	s := &wsServer{onText: onText}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		stall := s.stall > 0
		if stall {
			s.stall--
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
		sc := &serverConn{conn: conn, br: brw.Reader}
		ws := &wsConn{conn: conn, br: brw.Reader}
		for {
			op, _, payload, err := ws.readFrame()
			if err != nil {
				return
			}
			switch op {
			case opText:
				s.mu.Lock()
				s.got = append(s.got, string(payload))
				s.mu.Unlock()
				if s.onText != nil {
					s.onText(sc, string(payload))
				}
			case opClose:
				sc.frame(opClose, true, payload)
				return
			case opPong:
				s.mu.Lock()
				s.got = append(s.got, "pong:"+string(payload))
				s.mu.Unlock()
			}
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *wsServer) url() string { return "ws" + strings.TrimPrefix(s.URL, "http") + "/" }

func (s *wsServer) messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.got...)
}

func TestWebSocketMessagesBothWays(t *testing.T) {
	s := newWSServer(t, func(c *serverConn, text string) {
		switch text {
		case "ping me":
			c.frame(opPing, true, []byte("p1"))
			c.text("pinged")
		case "in pieces":
			c.frame(opText, false, []byte("one, "))
			c.frame(opPing, true, nil) // a control frame between the pieces
			c.frame(opCont, false, []byte("two, "))
			c.frame(opCont, true, []byte("three"))
		case "big":
			c.text(strings.Repeat("x", 70000))
		case "bye":
			c.frame(opClose, true, []byte{0x03, 0xe8})
		}
	})
	ws, err := wsDial(context.Background(), s.url())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ send, want string }{
		{"ping me", "pinged"}, {"in pieces", "one, two, three"}, {"big", strings.Repeat("x", 70000)},
	} {
		if err := ws.Send(c.send); err != nil {
			t.Fatal(err)
		}
		got, err := ws.Recv()
		if err != nil || got != c.want {
			t.Fatalf("%s: %q (%d bytes), %v", c.send, got[:min(len(got), 40)], len(got), err)
		}
	}
	ws.Send(strings.Repeat("é", 40000)) // a long message from us: the 64-bit length
	ws.Send("bye")
	if _, err := ws.Recv(); err != errNormalClose {
		t.Fatalf("after a close frame: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	got := s.messages()
	if !contains(got, "pong:p1") || !contains(got, strings.Repeat("é", 40000)) {
		t.Errorf("the server got %d messages; no pong or no long one", len(got))
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestWebSocketRefusedHandshake(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	_, err := wsDial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/")
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("want a 503, got %v", err)
	}
	if !retryWorthIt(err) {
		t.Error("a refused handshake is worth another try, as in Python")
	}
}

// A handshake taken and never answered costs the stagger, not the deadline: the second
// attempt wins (#96).
func TestStaggeredConnectRacesAStalledHandshake(t *testing.T) {
	s := newWSServer(t, nil)
	s.stall = 1
	start := time.Now()
	conn, info, err := staggered(func(ctx context.Context) (*wsConn, error) { return wsDial(ctx, s.url()) },
		200*time.Millisecond, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Abort()
	if info.attempts != 2 || info.won != 2 {
		t.Errorf("attempts %d, won %d; want the second of two", info.attempts, info.won)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestStaggeredConnectGivesUpAtOnceWhenRefused(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close() // nothing listens there now
	start := time.Now()
	_, _, err := staggered(func(ctx context.Context) (*wsConn, error) { return wsDial(ctx, "ws://"+addr+"/") },
		time.Second, 10*time.Second)
	if err == nil || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("err %v after %v; want a refusal at once", err, time.Since(start))
	}
	host, port, _ := net.SplitHostPort(addr)
	if got := connectError(err, host, 0); !strings.HasPrefix(got, "[Errno 111] Connect call failed ('127.0.0.1', ") && !strings.HasPrefix(got, "[Errno 61]") {
		t.Errorf("connectError: %q (port %s)", got, port)
	}
}

func TestStaggeredConnectTimesOut(t *testing.T) {
	s := newWSServer(t, nil)
	s.stall = 2
	_, _, err := staggered(func(ctx context.Context) (*wsConn, error) { return wsDial(ctx, s.url()) },
		100*time.Millisecond, 600*time.Millisecond)
	if got := connectError(err, "h", 1); got != "no answer in 0.6 s" {
		t.Errorf("%v: %q", err, got)
	}
}
