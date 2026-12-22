//go:build linux

package cli

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

// The Android driver tests can own a default port on 127.0.0.1 in another
// package process. Model that ownership on an ephemeral port, so this test
// itself cannot contend with the driver's fixed pairing port in CI.
func TestSetupRefusalUsesSeparateLoopback(t *testing.T) {
	other, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	port := other.Addr().(*net.TCPAddr).Port
	host := refuseSetupPorts(t, port)
	if host == "127.0.0.1" {
		t.Fatal("the setup fixture shares another package's loopback address")
	}
}

// A free port is not a refusal fixture: another listener could take it even
// after the preflight. The reservation must remain held until test cleanup.
func TestRefusalFixtureKeepsPortReserved(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1"} {
		t.Run(host, func(t *testing.T) {
			refuseLocalPorts(t, host, 3001)
			l, err := net.Listen("tcp", net.JoinHostPort(host, "3001"))
			if l != nil {
				l.Close()
			}
			if !errors.Is(err, syscall.EADDRINUSE) {
				t.Fatalf("another listener can claim the refusal fixture: %v", err)
			}
		})
	}
}
