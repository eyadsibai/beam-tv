//go:build linux || darwin

package simtest

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

// SamePort listens at address on the port of what open opens, elsewhere, at any free one. A port
// that's free there may be taken at address: then open is called again, for another. What it opened
// before must stay open until the test is over, or the same port could come back.
func SamePort(t testing.TB, address string, open func() (port string)) net.Listener {
	t.Helper()
	var err error
	for range 50 {
		var l net.Listener
		if l, err = net.Listen("tcp", net.JoinHostPort(address, open())); err == nil {
			return l
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			break
		}
	}
	t.Fatal(err)
	return nil
}
