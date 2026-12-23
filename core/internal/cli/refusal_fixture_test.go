package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// These tests exercise a TV that the OS refuses to connect to. A loopback
// alias absent from a host's interface can instead drop its SYN packets and
// spend the production connection timeout. Verify the fixture before invoking
// the command, without shortening the command or driver deadline. A previous
// simulator may still be releasing its ports after the lock was acquired.
func probeRefusal(host string, ports []int, wait time.Duration) error {
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return fmt.Errorf("refusal fixture needs a loopback address: %q", host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	dialer := net.Dialer{}
	for _, port := range ports {
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		var lastErr error
		for {
			conn, err := dialer.DialContext(ctx, "tcp", addr)
			if conn != nil {
				conn.Close()
				err = errors.New("port accepted a connection")
			}
			if errors.Is(err, syscall.ECONNREFUSED) {
				break
			}
			if ctx.Err() == nil || lastErr == nil {
				lastErr = err
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("refusal fixture %s must give ECONNREFUSED, got %v", addr, lastErr)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	return nil
}

// Keep the TV's fixed ports on an actual loopback address. Linux reserves
// them with non-listening sockets. On Darwin those sockets drop SYNs, so the
// simulator turn keeps genuinely unbound ports available instead. IPv6
// loopback keeps the unavailable TV distinct from a live IPv4 speaker.
func refuseLocalPorts(t *testing.T, host string, ports ...int) {
	t.Helper()
	if host != "127.0.0.1" && host != "::1" {
		t.Fatalf("refusal fixture needs an assigned loopback, got %s", host)
	}
	simtest.Alone(t)
	fds, err := prepareRefusalPorts(runtime.GOOS, host, ports, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	holdRefusalPorts(t, fds)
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
		fds, err = prepareRefusalPorts(runtime.GOOS, candidate, ports, 2*time.Second)
		host = candidate
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	holdRefusalPorts(t, fds)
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

func holdRefusalPorts(t *testing.T, fds []int) {
	t.Helper()
	t.Cleanup(func() {
		for _, fd := range fds {
			if err := syscall.Close(fd); err != nil {
				t.Errorf("close refusal reservation: %v", err)
			}
		}
	})
}

// Select the refusal strategy for a test runner. Darwin's simulator turn
// and serial Nix test phase guard the unbound ports. Linux's bound sockets
// preserve ownership across concurrent package tests.
func prepareRefusalPorts(goos, host string, ports []int, wait time.Duration) ([]int, error) {
	var fds []int
	if goos != "darwin" {
		var err error
		fds, err = bindRefusalPorts(host, ports)
		if err != nil {
			return nil, err
		}
	}
	if err := probeRefusal(host, ports, wait); err != nil {
		for _, fd := range fds {
			syscall.Close(fd)
		}
		return nil, err
	}
	return fds, nil
}

// The Mac's kernel drops connections to a bound-but-not-listening socket.
// Keep its port unbound while the simulator turn is held.
func TestDarwinRefusalPreparationKeepsPortUnbound(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1"} {
		t.Run(host, func(t *testing.T) {
			simtest.Alone(t)
			fds, err := prepareRefusalPorts("darwin", host, []int{3001}, time.Second)
			defer func() {
				for _, fd := range fds {
					syscall.Close(fd)
				}
			}()
			if err != nil || len(fds) != 0 {
				t.Fatalf("Darwin refusal must not bind a socket: %d descriptors, %v", len(fds), err)
			}
			if err := probeRefusal(host, []int{3001}, time.Second); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A busy localhost port must stop the Darwin fixture before the command runs.
func TestDarwinRefusalPreparationRefusesBusyPort(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	accepted, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		first := true
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
			if first {
				close(accepted)
				first = false
			}
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	start := time.Now()
	fds, err := prepareRefusalPorts("darwin", "127.0.0.1", []int{port}, 500*time.Millisecond)
	defer func() {
		for _, fd := range fds {
			syscall.Close(fd)
		}
	}()
	if err == nil || len(fds) != 0 {
		t.Fatalf("busy port must fail the refusal preflight: %d descriptors, %v", len(fds), err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("busy port preflight exceeded its bounded wait: %s", elapsed)
	}
	select {
	case <-accepted:
	case <-time.After(time.Second):
		t.Fatal("the preflight never tried the busy listener")
	}
}

// The simulator before this test may be releasing its listener. Give a
// transient connection a bounded opportunity to turn into a kernel refusal.
func TestDarwinRefusalPreparationWaitsForReleasedPort(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, _ := listener.Accept()
		if conn != nil {
			conn.Close()
		}
		listener.Close()
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	fds, err := prepareRefusalPorts("darwin", "127.0.0.1", []int{port}, time.Second)
	defer func() {
		for _, fd := range fds {
			syscall.Close(fd)
		}
	}()
	if err != nil || len(fds) != 0 {
		t.Fatalf("released port should give a refusal: %d descriptors, %v", len(fds), err)
	}
}
