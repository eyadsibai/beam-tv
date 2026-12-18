//go:build linux || darwin

package cast_test

import (
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/cast"
)

func TestCloseReleasesListenersAndPendingHandshakes(t *testing.T) {
	host := contract.Loopback(t, cast.CastPort, cast.HTTPPort, cast.HTTPSPort)
	s, err := cast.Start(cast.Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	// A plain connection to each listener never finishes a TLS handshake or
	// an HTTP request. Closing the simulator must not wait for a deadline.
	for _, port := range []int{cast.CastPort, cast.HTTPPort, cast.HTTPSPort} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
	}
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("closing the simulator left pending clients")
	}
	next, err := cast.Start(cast.Options{Host: host})
	if err != nil {
		t.Fatal("reopening the ports:", err)
	}
	t.Cleanup(func() { next.Close() })
}

func TestRequiresNumericLoopback(t *testing.T) {
	for _, host := range []string{"localhost", "not-a-host.invalid", "192.0.2.1"} {
		s, err := cast.Start(cast.Options{Host: host})
		if err == nil {
			s.Close()
			t.Fatalf("simulator accepted %q", host)
		}
	}
}
