//go:build linux || darwin

package contract

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// Loopback is an address for a simulator that needs a TV's own fixed ports, free on it for
// TCP and UDP. On Linux it's the test's own, anywhere in 127.0.0.0/8. Elsewhere there's only
// 127.0.0.1, so the tests that ask for it take turns, this run's and any other's.
func Loopback(t testing.TB, ports ...int) string {
	t.Helper()
	if runtime.GOOS == "linux" {
		for range 20 {
			host := fmt.Sprintf("127.%d.%d.%d", 64+rand.IntN(180), rand.IntN(256), 1+rand.IntN(254))
			if portsFree(host, ports) {
				return host
			}
		}
		t.Fatalf("no loopback address has ports %v free", ports)
	}
	// Beside the run's folder, so every run of this user finds the same one
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(run.root), fmt.Sprintf("beam-contract-%d.lock", os.Getuid())),
		os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	for err = syscall.EINTR; err == syscall.EINTR; { // a signal to this process ends the wait
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
	}
	if err != nil {
		t.Fatal(err)
	}
	// The simulator before this one may take a moment to let them go
	free := wait(5*time.Second, func() bool { return portsFree("127.0.0.1", ports) })
	Need(t, free, fmt.Sprintf("needs ports %v on 127.0.0.1, and they're taken", ports))
	return "127.0.0.1"
}

// portsFree is whether the ports can be had on host, for TCP and UDP. No program is started
// meanwhile: one would be born holding the sockets that look, and for a moment the ports
// would be taken after all.
func portsFree(host string, ports []int) bool {
	syscall.ForkLock.RLock() // (not net.Listen, which takes it too on macOS)
	defer syscall.ForkLock.RUnlock()
	for _, port := range ports {
		for _, kind := range []int{syscall.SOCK_STREAM, syscall.SOCK_DGRAM} {
			fd, err := syscall.Socket(syscall.AF_INET, kind, 0)
			if err != nil {
				return false
			}
			defer syscall.Close(fd)
			if kind == syscall.SOCK_STREAM { // as net.Listen does: a connection that has ended doesn't hold it
				syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			}
			if err := syscall.Bind(fd, &syscall.SockaddrInet4{Port: port, Addr: netip.MustParseAddr(host).As4()}); err != nil {
				return false
			}
			if kind == syscall.SOCK_STREAM && syscall.Listen(fd, 1) != nil {
				return false
			}
		}
	}
	return true
}
