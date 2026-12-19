//go:build linux || darwin

package simtest

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// A POST goes on a connection of its own, as Go's transport doesn't send one again: a simulator
// that hangs up after a reply that didn't say it would (a misbehaving one's raw answer) would
// otherwise have it on a connection it's closing. Here the server answers one request a
// connection, and hangs up on a second, as if it had closed the connection just then.
func TestPOSTOnANewConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	answered := map[string]bool{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		again := answered[r.RemoteAddr]
		answered[r.RemoteAddr] = true
		mu.Unlock()
		if again {
			panic(http.ErrAbortHandler)
		}
		w.Write([]byte("ok"))
	})}
	go srv.Serve(l)
	defer srv.Close()
	port := l.Addr().(*net.TCPAddr).Port
	tv := TV{Names: func(string) [][2]string { return nil }}
	got := tv.play(t, "127.0.0.1", []Step{
		{Op: "http", Method: "GET", Port: port, Path: "/a"},
		{Op: "http", Method: "POST", Port: port, Path: "/b", Body: "x"},
		{Op: "http", Method: "PUT", Port: port, Path: "/c", Body: "y"},
	})
	if strings.Contains(got, "hung up on") || strings.Count(got, "200 OK") != 3 {
		t.Errorf("%s", got)
	}
}
