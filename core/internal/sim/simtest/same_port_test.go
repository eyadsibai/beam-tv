//go:build linux || darwin

package simtest

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

func TestSamePortTriesAnotherWhenItsTaken(t *testing.T) {
	var opened []string
	l := SamePort(t, "::1", func() (port string) {
		if len(opened) < 2 { // another program has it at the other address
			port = takenAtBoth(t)
		} else {
			port = freeIPv4(t)
		}
		opened = append(opened, port)
		return port
	})
	defer l.Close()
	if _, port, _ := net.SplitHostPort(l.Addr().String()); len(opened) < 3 || port != opened[len(opened)-1] {
		t.Errorf("it listens on %s, after %v", port, opened)
	}
}

// freeIPv4 is a port that was free at 127.0.0.1, held until the test is over.
func freeIPv4(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

// takenAtBoth is a port held at 127.0.0.1 and at ::1 until the test is over. One that something else
// has at ::1 may be let go at any time, so it takes another. Without IPv6 the test is skipped.
func takenAtBoth(t *testing.T) string {
	t.Helper()
	var err error
	for range 50 {
		port := freeIPv4(t)
		var l net.Listener
		if l, err = net.Listen("tcp6", net.JoinHostPort("::1", port)); err == nil {
			t.Cleanup(func() { l.Close() })
			return port
		}
		if errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT) {
			t.Skip("no ::1 here: ", err)
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			break
		}
	}
	t.Fatal(err)
	return ""
}
