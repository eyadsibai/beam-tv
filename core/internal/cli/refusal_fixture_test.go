package cli

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

// These tests exercise a TV that the OS refuses to connect to. A loopback
// alias absent from a host's interface can instead drop its SYN packets and
// spend the production connection timeout. Verify the fixture before invoking
// the command, without shortening the command or driver deadline.
func requireRefusal(t *testing.T, host string, ports ...int) {
	t.Helper()
	for _, port := range ports {
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if conn != nil {
			conn.Close()
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("refusal fixture %s must give ECONNREFUSED, got %v", addr, err)
		}
	}
}

// Hold the TV's fixed ports on an actual loopback address without listening.
// The kernel refuses every connection, and no other process can claim a port
// between the fixture's check and the command. IPv6 loopback lets a test keep
// its unavailable TV distinct from an IPv4 speaker whose HTTP server is live.
func refuseLocalPorts(t *testing.T, host string, ports ...int) {
	t.Helper()
	if host != "127.0.0.1" && host != "::1" {
		t.Fatalf("refusal fixture needs an assigned loopback, got %s", host)
	}
	ip := netip.MustParseAddr(host)
	simtest.Alone(t)
	for _, port := range ports {
		family := syscall.AF_INET
		var addr syscall.Sockaddr
		if ip.Is4() {
			addr = &syscall.SockaddrInet4{Port: port, Addr: ip.As4()}
		} else {
			family = syscall.AF_INET6
			addr = &syscall.SockaddrInet6{Port: port, Addr: ip.As16()}
		}
		fd, err := syscall.Socket(family, syscall.SOCK_STREAM, syscall.IPPROTO_TCP)
		if err != nil {
			t.Fatal(err)
		}
		syscall.CloseOnExec(fd)
		t.Cleanup(func() {
			if err := syscall.Close(fd); err != nil {
				t.Errorf("close refusal reservation: %v", err)
			}
		})
		if err := syscall.Bind(fd, addr); err != nil {
			t.Fatalf("reserve refusal fixture %s:%d: %v", host, port, err)
		}
	}
	requireRefusal(t, host, ports...)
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
