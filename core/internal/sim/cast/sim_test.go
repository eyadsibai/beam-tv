//go:build linux || darwin

package cast

import (
	"math"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestCloseReleasesListenersAndPendingHandshakes(t *testing.T) {
	host := contract.Loopback(t, CastPort, HTTPPort, HTTPSPort)
	s, err := Start(Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	// A plain connection to each listener never finishes a TLS handshake or
	// an HTTP request. Closing the simulator must not wait for a deadline.
	for _, port := range []int{CastPort, HTTPPort, HTTPSPort} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
	}
	// Observe all three connections admitted, so the close exercises pending
	// clients even on a runner that schedules the accept goroutines late.
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		open := len(s.sockets)
		s.mu.Unlock()
		if open == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d pending connections admitted", open)
		}
		time.Sleep(10 * time.Millisecond)
	}
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("closing the simulator left pending clients")
	}
	next, err := Start(Options{Host: host})
	if err != nil {
		t.Fatal("reopening the ports:", err)
	}
	t.Cleanup(func() { next.Close() })
}

func TestRequiresNumericLoopback(t *testing.T) {
	for _, host := range []string{"localhost", "not-a-host.invalid", "192.0.2.1"} {
		s, err := Start(Options{Host: host})
		if err == nil {
			s.Close()
			t.Fatalf("simulator accepted %q", host)
		}
	}
}

// Independent CPython 3.14 round(value, places) results, as the old Cast
// simulator used for receiver volume and media position. Scaling the float
// before rounding can introduce a second tie or overflow a finite value.
func TestRoundMatchesPython(t *testing.T) {
	for _, c := range []struct {
		value  float64
		places int
		want   float64
	}{
		{0.12345, 4, 0.1235},
		{0.12355, 4, 0.1235},
		{1.2345, 3, 1.234},
		{0.0005, 3, 0.001},
		{0.5, 0, 0},
		{1.5, 0, 2},
		{-0.0004, 3, math.Copysign(0, -1)},
		{1e308, 3, 1e308},
		{-1e308, 3, -1e308},
	} {
		if got := round(c.value, c.places); math.Float64bits(got) != math.Float64bits(c.want) {
			t.Errorf("round(%g, %d) = %g, CPython says %g", c.value, c.places, got, c.want)
		}
	}
}
