//go:build linux || darwin

package simtest

import (
	"net"
	"testing"
)

func TestSamePortTriesAnotherWhenItsTaken(t *testing.T) {
	var opened []string
	l := SamePort(t, "::1", func() string {
		first, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { first.Close() })
		_, port, _ := net.SplitHostPort(first.Addr().String())
		opened = append(opened, port)
		if len(opened) < 3 { // another program has it at the other address
			taken, err := net.Listen("tcp6", net.JoinHostPort("::1", port))
			if err != nil {
				t.Skip("no ::1 here: ", err)
			}
			t.Cleanup(func() { taken.Close() })
		}
		return port
	})
	defer l.Close()
	if _, port, _ := net.SplitHostPort(l.Addr().String()); len(opened) < 3 || port != opened[len(opened)-1] {
		t.Errorf("it listens on %s, after %v", port, opened)
	}
}
