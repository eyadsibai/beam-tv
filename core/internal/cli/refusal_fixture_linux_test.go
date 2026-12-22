//go:build linux

package cli

import (
	"net"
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
