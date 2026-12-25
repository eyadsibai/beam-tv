package netdial

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

// deaf is c without a network, until heard is called.
func deaf(t *testing.T, c net.Conn) (heard func()) {
	t.Helper()
	if err := simkit.Deafen(c); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := simkit.Hear(c); err != nil {
			t.Fatal(err)
		}
	}
}

// pair is a connection, over TLS or not, and the other end: its lines, and its TCP connection.
func pair(t *testing.T, ctx context.Context, overTLS bool) (c net.Conn, lines <-chan string, peer net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	accepted, ch := make(chan net.Conn, 1), make(chan string, 10)
	server := httptest.NewUnstartedServer(nil) // its certificate
	server.StartTLS()
	t.Cleanup(server.Close)
	go func() {
		defer close(ch)
		raw, err := l.Accept()
		if err != nil {
			return
		}
		accepted <- raw
		in := raw
		if overTLS {
			in = tls.Server(raw, &tls.Config{Certificates: server.TLS.Certificates})
		}
		for s := bufio.NewScanner(in); s.Scan(); {
			ch <- s.Text()
		}
	}()
	if overTLS {
		c, err = DialTLS(ctx, "tcp", l.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	} else {
		c, err = Dialer{}.DialContext(ctx, "tcp", l.Addr().String())
	}
	if err != nil {
		t.Fatal(err)
	}
	peer = <-accepted
	t.Cleanup(func() { c.Close(); peer.Close() })
	c.Write([]byte("first\n"))
	if got := <-ch; got != "first" {
		t.Fatalf("got %q", got)
	}
	return c, ch, peer
}

// What the network held back when the connection ended never arrives, though the network is back.
func TestAnsweredWithin(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	for name, overTLS := range map[string]bool{"tcp": false, "tls": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, lines, peer := pair(t, t.Context(), overTLS)
			if err := AnsweredWithin(c, time.Second); err != nil {
				t.Fatal(err)
			}
			heard := deaf(t, peer)
			c.Write([]byte("key\n"))
			c.SetReadDeadline(time.Now().Add(20 * time.Second))
			if _, err := c.Read(make([]byte, 1)); !errors.Is(err, syscall.ETIMEDOUT) {
				t.Fatalf("the connection: %v", err)
			}
			heard()
			select {
			case got, open := <-lines:
				if open {
					t.Errorf("%q came", got)
				}
			case <-time.After(3 * time.Second):
			}
		})
	}
}

// Without a limit, or within it, it comes once the network is back.
func TestAnsweredInTime(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	for name, d := range map[string]time.Duration{"no limit": 0, "a longer limit": time.Minute} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, lines, peer := pair(t, t.Context(), false)
			if err := errors.Join(AnsweredWithin(c, time.Second), AnsweredWithin(c, d)); err != nil {
				t.Fatal(err)
			}
			heard := deaf(t, peer)
			c.Write([]byte("text\n"))
			time.Sleep(2 * time.Second)
			heard()
			if got := <-lines; got != "text" {
				t.Errorf("got %q", got)
			}
		})
	}
}

func TestAnsweredWithinOtherConnections(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if err := AnsweredWithin(a, time.Second); !errors.Is(err, errNoLimit) {
		t.Errorf("a pipe: %v", err)
	}
}

// The connections of a context that's Limited have the limit from the start.
func TestLimited(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	for name, overTLS := range map[string]bool{"tcp": false, "tls": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _, peer := pair(t, Limited(t.Context(), time.Second), overTLS)
			deaf(t, peer)
			c.Write([]byte("key\n"))
			c.SetReadDeadline(time.Now().Add(20 * time.Second))
			if _, err := c.Read(make([]byte, 1)); !errors.Is(err, syscall.ETIMEDOUT) {
				t.Errorf("the connection: %v", err)
			}
		})
	}
}
