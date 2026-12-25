package lg

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// freshKey saves a key for conf, used at the time given.
func freshKey(t *testing.T, conf tvConf, at time.Time) {
	t.Helper()
	keyfile, err := conf.keyFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(keyfile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyfile, []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(keyfile, at, at); err != nil {
		t.Fatal(err)
	}
}

// A TV that takes the connection and then answers nothing, not the pairing and not the
// goodbye (a TLS close it never answers): the peek keeps to its wait, and drops the
// connection itself rather than waiting on the TV.
func TestPeekForegroundKeepsToItsLimitWhenTheCloseStalls(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	gone := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n"))
		io.Copy(io.Discard, conn) // reads everything, answers nothing, until the client goes
		close(gone)
	}))
	t.Cleanup(srv.Close)
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	conf := tvConf{name: "living", host: host}
	freshKey(t, conf, time.Now()) // a key used lately, so it does connect
	start := time.Now()
	if _, app := peekOn(context.Background(), &TV{conf: conf, host: host, port: port, say: io.Discard}, 300*time.Millisecond, false, true); app != "" {
		t.Errorf("app %q", app)
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Errorf("took %v for a 300ms wait", took)
	}
	select {
	case <-gone:
	case <-time.After(3 * time.Second):
		t.Error("the connection was never dropped")
	}
}

// The peek asks quietly, so it never connects with no key, or one the TV hasn't taken
// lately (webOS has no registration that can't prompt); with a fresh one it does.
func TestPeekForegroundNeverConnectsWithoutAFreshKey(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	// peekForeground asks the TV's own port, 3001: a loopback address of the test's own
	l, err := net.Listen("tcp", "127.31.7.9:3001")
	if err != nil {
		t.Skipf("can't listen on 127.31.7.9:3001: %v", err)
	}
	t.Cleanup(func() { l.Close() })
	var accepts atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			c.Close()
		}
	}()
	conf := tvConf{name: "living", host: "127.31.7.9"}
	if app := peekForeground(t.Context(), conf, conf.host, time.Second); app != "" || accepts.Load() != 0 {
		t.Errorf("not paired: %q, %d connections", app, accepts.Load())
	}
	freshKey(t, conf, time.Now().Add(-keyFresh-time.Minute))
	if app := peekForeground(t.Context(), conf, conf.host, time.Second); app != "" || accepts.Load() != 0 {
		t.Errorf("key not used lately: %q, %d connections", app, accepts.Load())
	}
	freshKey(t, conf, time.Now())
	peekForeground(t.Context(), conf, conf.host, time.Second)
	if accepts.Load() == 0 {
		t.Error("a fresh key: never connected (so the checks above prove nothing)")
	}
}
