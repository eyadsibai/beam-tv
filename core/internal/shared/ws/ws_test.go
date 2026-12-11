package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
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
}
