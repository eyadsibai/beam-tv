//go:build linux || darwin

package contract

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// oneLoopbackVar has a Linux run act as macOS does, with only 127.0.0.1: a test that starts
// two simulators then fails there too (it would wait for its own turn on a Mac), and CI's
// Linux jobs can say so before a Mac does.
const oneLoopbackVar = "RIMOKON_TEST_ONE_LOOPBACK"

// OneLoopback is whether simulators have only 127.0.0.1, one test at a time: on macOS, and
// on Linux with RIMOKON_TEST_ONE_LOOPBACK=1. A test with two simulators can't run then.
func OneLoopback() bool { return runtime.GOOS != "linux" || os.Getenv(oneLoopbackVar) == "1" }

// TwoSimulators is the reason a test with two simulators skips when there's one loopback
// address.
const TwoSimulators = "two simulators need two loopback addresses, and there is only 127.0.0.1 (macOS, or " + oneLoopbackVar + "=1)"

// Loopback is an address for a simulator, with ports (a TV's own fixed ones) free on it for
// TCP and UDP. On Linux it's the test's own, anywhere in 127.0.0.0/8. With OneLoopback
// there's only 127.0.0.1, so the tests that ask for it with ports take turns, this run's and
// any other's; one on random ports (no ports) needs no turn.
func Loopback(t testing.TB, ports ...int) string {
	t.Helper()
	// Beside the run's folder, so every run of this user finds the same one
	lock := filepath.Join(filepath.Dir(run.root), fmt.Sprintf("beam-contract-%d.lock", os.Getuid()))
	return loopback(t, OneLoopback(), lock, ports)
}

// loopback is Loopback, with the turns taken on the lock file at lockPath when one.
func loopback(t testing.TB, one bool, lockPath string, ports []int) string {
	t.Helper()
	if !one {
		for range 20 {
			host := fmt.Sprintf("127.%d.%d.%d", 64+rand.IntN(180), rand.IntN(256), 1+rand.IntN(254))
			if portsFree(host, ports) {
				return host
			}
		}
		t.Fatalf("no loopback address has ports %v free", ports)
	}
	if len(ports) == 0 { // random ports: nothing to clash with, so no turn
		return "127.0.0.1"
	}
	takeTurn(t)
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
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

// holding is the tests of this process that have 127.0.0.1 now, by name.
var holding = struct {
	sync.Mutex
	names map[string]bool
}{names: map[string]bool{}}

// takeTurn notes that t has 127.0.0.1 until it ends, or fails it if t, or a test t is a
// subtest of, has it already: t would wait for its own turn forever, and so would every
// test that asks after it.
func takeTurn(t testing.TB) {
	t.Helper()
	name := t.Name()
	holding.Lock()
	defer holding.Unlock()
	for held := range holding.names {
		if name == held || strings.HasPrefix(name, held+"/") {
			t.Fatalf("%s already has 127.0.0.1, and would wait for its own turn forever: %s", held, TwoSimulators)
		}
	}
	holding.names[name] = true
	t.Cleanup(func() {
		holding.Lock()
		defer holding.Unlock()
		delete(holding.names, name)
	})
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
