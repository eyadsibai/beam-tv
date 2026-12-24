package atvremote

import (
	"errors"
	"net"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// Its pairing port refuses, and the remote's still answers.
func TestPairShut(t *testing.T) {
	s, err := Start(Options{PairShut: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	dial := func(port int) error {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(port)), time.Second)
		if err == nil {
			c.Close()
		}
		return err
	}
	if err := dial(s.PairPort()); s.PairPort() == 0 || !errors.Is(err, syscall.ECONNREFUSED) {
		t.Errorf("the pairing port, %d: %v", s.PairPort(), err)
	}
	if err := dial(s.APIPort()); err != nil {
		t.Errorf("the remote's port: %v", err)
	}
}
