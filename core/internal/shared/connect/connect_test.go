package connect

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

func TestARefusedHandshakeIsWorthAnotherTry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	_, err := ws.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/")
	if err == nil || !RetryWorthIt(err) {
		t.Errorf("a refused handshake is worth another try, as in Python: %v", err)
	}
	if Refused(err) {
		t.Error("a handshake the server answered isn't a refused connection")
	}
}

// A handshake taken and never answered costs the stagger, not the deadline: the second
// attempt wins (#96).
func TestStaggeredConnectRacesAStalledHandshake(t *testing.T) {
	s := wstest.New(t, nil)
	s.Stall = 1
	start := time.Now()
	conn, info, err := Staggered(t.Context(), func(ctx context.Context) (*ws.Conn, error) { return ws.Dial(ctx, s.WSURL()) },
		200*time.Millisecond, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Abort()
	if info.Attempts != 2 || info.Won != 2 {
		t.Errorf("attempts %d, won %d; want the second of two", info.Attempts, info.Won)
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
	_, _, err := Staggered(t.Context(), func(ctx context.Context) (*ws.Conn, error) { return ws.Dial(ctx, "ws://"+addr+"/") },
		time.Second, 10*time.Second)
	if err == nil || !Refused(err) || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("err %v after %v; want a refusal at once", err, time.Since(start))
	}
	host, port, _ := net.SplitHostPort(addr)
	if got := Describe(err, host, 0); !strings.HasPrefix(got, "[Errno 111] Connect call failed ('127.0.0.1', ") && !strings.HasPrefix(got, "[Errno 61]") {
		t.Errorf("connectError: %q (port %s)", got, port)
	}
}

func TestStaggeredConnectTimesOut(t *testing.T) {
	s := wstest.New(t, nil)
	s.Stall = 2
	_, _, err := Staggered(t.Context(), func(ctx context.Context) (*ws.Conn, error) { return ws.Dial(ctx, s.WSURL()) },
		100*time.Millisecond, 600*time.Millisecond)
	if got := Describe(err, "h", 1); got != "no answer in 0.6 s" {
		t.Errorf("%v: %q", err, got)
	}
}
