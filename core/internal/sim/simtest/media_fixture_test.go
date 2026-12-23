//go:build linux || darwin

package simtest

import (
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
	"time"
)

func TestCloseOnAcceptKeepsItsAddressAndClosesEveryConnection(t *testing.T) {
	address := CloseOnAccept(t)
	// A genuine listening endpoint must accept the TCP connection, then
	// end it without an HTTP response. Reusing the address must work too.
	for range 3 {
		conn, err := net.DialTimeout("tcp4", address, 2*time.Second)
		if err != nil {
			t.Fatalf("failed-media fixture didn't accept a connection: %v", err)
		}
		if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			conn.Close()
			t.Fatal(err)
		}
		n, err := conn.Read(make([]byte, 1))
		conn.Close()
		if n != 0 || !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("fixture didn't close without a response: bytes=%d, err=%v", n, err)
		}
	}
	other, err := net.Listen("tcp4", address)
	if err == nil {
		other.Close()
		t.Fatal("failed-media fixture released its listening address")
	}
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("checking the reserved fixture address: %v", err)
	}
}
