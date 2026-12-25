//go:build linux || darwin

package demomode

import (
	"net"
	"syscall"
	"testing"
)

func TestOnlyAPortThatTakesConnectionsIsListening(t *testing.T) {
	socket := func() int {
		t.Helper()
		fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { syscall.Close(fd) })
		if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
			t.Fatal(err)
		}
		return fd
	}
	bound, open, connected := socket(), socket(), socket()
	if err := syscall.Listen(open, 1); err != nil {
		t.Fatal(err)
	}
	at, err := syscall.Getsockname(open)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Connect(connected, at); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		fd   int
		want bool
	}{"listening": {open, true}, "only bound": {bound, false}, "connected": {connected, false}} {
		if got := listening(tc.fd); got != tc.want {
			t.Errorf("%s: %t", name, got)
		}
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	if !listenerOpen(l) {
		t.Error("Go's own listener")
	}
	l.Close()
	if listenerOpen(l) || listenerOpen(nil) {
		t.Error("a closed listener, or none")
	}
}
