package ws

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

func TestWebSocketMessagesBothWays(t *testing.T) {
	s := wstest.New(t, func(c *wstest.Conn, text string) {
		switch text {
		case "ping me":
			c.Frame(wstest.OpPing, true, []byte("p1"))
			c.Text("pinged")
		case "in pieces":
			c.Frame(wstest.OpText, false, []byte("one, "))
			c.Frame(wstest.OpPing, true, nil) // a control frame between the pieces
			c.Frame(wstest.OpCont, false, []byte("two, "))
			c.Frame(wstest.OpCont, true, []byte("three"))
		case "big":
			c.Text(strings.Repeat("x", 70000))
		case "bye":
			c.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
		}
	})
	ws, err := Dial(context.Background(), s.WSURL())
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
	if _, err := ws.Recv(); err != ErrNormalClose {
		t.Fatalf("after a close frame: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	got := s.Messages()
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
	_, err := Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/")
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("want a 503, got %v", err)
	}
	var he HandshakeError
	if !errors.As(err, &he) || he.Status() != "503 Service Unavailable" {
		t.Errorf("status %q, want the server's code and its standard text", he.Status())
	}
}

// A refused handshake is said by its code and Go's text for it: the server's own words may
// repeat what the link carried (a token).
func TestRefusedHandshakeNeverSaysTheServersWords(t *testing.T) {
	for line, want := range map[string]string{
		"HTTP/1.1 403 27182818":       "server rejected WebSocket connection: HTTP 403 Forbidden",
		"HTTP/1.1 403":                "server rejected WebSocket connection: HTTP 403 Forbidden",
		"HTTP/1.1 499 token 27182818": "server rejected WebSocket connection: HTTP 499",
		"HTTP/1.1 27182818 no":        "did not receive a valid HTTP response",
		"HTTP/1.1 27182818":           "did not receive a valid HTTP response",
		"HTTP/27182818 x":             "did not receive a valid HTTP response",
	} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Read(make([]byte, 4096))
			io.WriteString(c, line+"\r\nX-Token: 27182818\r\n\r\n")
			c.Close()
		}()
		_, err = Dial(context.Background(), "ws://"+l.Addr().String()+"/?token=27182818")
		l.Close()
		if err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", line, err, want)
		}
	}
}

// DialTLS takes the TLS settings it's given: here a minimum the server's maximum is below.
func TestDialTLSTakesItsConfig(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.TLS = &tls.Config{MaxVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	url := "wss" + strings.TrimPrefix(srv.URL, "https") + "/"
	cfg := TLSConfig("127.0.0.1")
	cfg.MinVersion = tls.VersionTLS13
	if _, err := DialTLS(context.Background(), url, cfg); err == nil || !strings.Contains(err.Error(), "protocol version") {
		t.Errorf("TLS 1.3 at least against a 1.2 server: %v", err)
	}
	if _, err := DialTLS(context.Background(), url, nil); err == nil || strings.Contains(err.Error(), "protocol version") {
		t.Errorf("the default settings: %v (want the handshake to pass TLS and fail at HTTP)", err)
	}
}

// A URL that doesn't parse is ErrBadURL, never url.Parse's error, which quotes the URL and
// with it any token in its query or path.
func TestBadURLNeverQuotesIt(t *testing.T) {
	for _, u := range []string{"wss://[fe80::1%lo]:8002/x?token=31415926", "wss://a b:8002/x?token=31415926",
		"wss://a%zz:8002/x?token=31415926", "wss://127.0.0.1:3001/resources/31415926/%zz"} {
		_, err := Dial(context.Background(), u)
		if !errors.Is(err, ErrBadURL) || strings.Contains(err.Error(), "31415926") {
			t.Errorf("%s: %v", u, err)
		}
	}
}

func TestDrainWithKeepaliveBoundsBlockedPing(t *testing.T) {
	client, peer := net.Pipe() // the peer neither reads the Ping nor sends anything
	defer client.Close()
	defer peer.Close()
	conn := &Conn{conn: client, br: bufio.NewReader(client)}
	ended := make(chan error, 1)
	go func() { ended <- conn.DrainWithKeepalive(10*time.Millisecond, 100*time.Millisecond, nil) }()
	select {
	case err := <-ended:
		if !errors.Is(err, ErrKeepaliveTimeout) {
			t.Fatalf("blocked Ping: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a blocked Ping write outlasted the keepalive timeout")
	}
}
