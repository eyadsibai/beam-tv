package cli

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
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
	simtest.Alone(t)
	fds, err := bindRefusalPorts(host, ports)
	if err != nil {
		t.Fatal(err)
	}
	holdRefusalPorts(t, host, fds, ports)
}

// Setup must reserve the TV's default ports. On Linux the Android driver
// package also uses the default pairing port on 127.0.0.1, so choose a
// separate loopback and retry if one of its ports is already reserved.
// On Darwin OwnHost selects 127.0.0.1 and Alone takes the simulator turn.
func refuseSetupPorts(t *testing.T, ports ...int) string {
	t.Helper()
	simtest.Alone(t)
	var host string
	var fds []int
	err := simkit.OwnHost(func(candidate string) error {
		var err error
		fds, err = bindRefusalPorts(candidate, ports)
		host = candidate
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	holdRefusalPorts(t, host, fds, ports)
	return host
}

// Reserve every port before handing the fixture over. OwnHost may retry
// EADDRINUSE, so release any partial reservation before returning an error.
func bindRefusalPorts(host string, ports []int) (fds []int, err error) {
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("refusal fixture needs a loopback address: %q", host)
	}
	defer func() {
		if err != nil {
			for _, fd := range fds {
				syscall.Close(fd)
			}
			fds = nil
		}
	}()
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
			return fds, err
		}
		syscall.CloseOnExec(fd)
		fds = append(fds, fd)
		if err := syscall.Bind(fd, addr); err != nil {
			return fds, fmt.Errorf("reserve refusal fixture %s:%d: %w", host, port, err)
		}
	}
	return fds, nil
}

func holdRefusalPorts(t *testing.T, host string, fds, ports []int) {
	t.Helper()
	t.Cleanup(func() {
		for _, fd := range fds {
			if err := syscall.Close(fd); err != nil {
				t.Errorf("close refusal reservation: %v", err)
			}
		}
	})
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
