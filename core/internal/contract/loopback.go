//go:build linux || darwin

package contract

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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
// those of any other in the same network; one on random ports (no ports) needs no turn.
func Loopback(t testing.TB, ports ...int) string {
	t.Helper()
	return loopback(t, OneLoopback(), turnsLock(run.root, run.ownNetwork), ports)
}

// turnsLock is the file that the tests of a run in root take their turns on: the run's own when it has
// a network of its own, else one beside its folder, so that every run of this user finds the same one.
func turnsLock(root string, ownNetwork bool) string {
	if ownNetwork {
		return filepath.Join(root, "turns.lock")
	}
	return filepath.Join(filepath.Dir(root), fmt.Sprintf("beam-contract-%d.lock", os.Getuid()))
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
	var by []string
	free := wait(5*time.Second, func() bool { by = taken("127.0.0.1", ports); return len(by) == 0 })
	Need(t, free, fmt.Sprintf("needs ports %v on 127.0.0.1, and they're taken: %s", ports, strings.Join(by, ", ")))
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

// portsFree is whether the ports can be had on host, for TCP and UDP.
func portsFree(host string, ports []int) bool { return len(taken(host, ports)) == 0 }

// taken is which of the ports can't be had on host, for TCP or UDP, each with what has it, where
// the system says (Linux). No program is started while it looks: one would be born holding the
// sockets that look, and for a moment the ports would be taken after all.
func taken(host string, ports []int) []string {
	syscall.ForkLock.RLock() // (not net.Listen, which takes it too on macOS)
	defer syscall.ForkLock.RUnlock()
	addr := netip.MustParseAddr(host)
	var said []string
	for _, port := range ports {
		for _, kind := range []int{syscall.SOCK_STREAM, syscall.SOCK_DGRAM} {
			if err := tryPort(addr, port, kind); err != nil {
				network := "TCP"
				if kind == syscall.SOCK_DGRAM {
					network = "UDP"
				}
				by := holders(network, addr, port)
				if len(by) == 0 {
					by = []string{err.Error()}
				}
				said = append(said, fmt.Sprintf("%s %d (%s)", network, port, strings.Join(by, "; ")))
			}
		}
	}
	return said
}

// tryPort is why a socket of this kind can't have the port on host.
func tryPort(host netip.Addr, port, kind int) error {
	fd, err := syscall.Socket(syscall.AF_INET, kind, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	if kind == syscall.SOCK_STREAM {
		// As net.Listen does: a server's connections that have ended don't hold its port. (One out
		// that was given the port does, for a minute.)
		syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	}
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Port: port, Addr: host.As4()}); err != nil {
		return err
	}
	if kind == syscall.SOCK_STREAM {
		return syscall.Listen(fd, 1)
	}
	return nil
}

// tcpStates are Linux's names for what /proc/net/tcp has as a number.
var tcpStates = map[string]string{"01": "ESTABLISHED", "02": "SYN_SENT", "03": "SYN_RECV", "04": "FIN_WAIT1", "05": "FIN_WAIT2",
	"06": "TIME_WAIT", "07": "CLOSE", "08": "CLOSE_WAIT", "09": "LAST_ACK", "0A": "LISTEN", "0B": "CLOSING", "0C": "NEW_SYN_RECV"}

// holders is the sockets that have the port on host, or on every address, as Linux lists them: the
// state of each, its address and whom it's connected to. Elsewhere there's no such list.
func holders(network string, host netip.Addr, port int) []string {
	var said []string
	for _, version := range []string{"", "6"} {
		list, err := os.ReadFile("/proc/net/" + strings.ToLower(network) + version)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(list), "\n") {
			f := strings.Fields(line) // its number, local and remote address, state...
			if len(f) < 4 {
				continue
			}
			local, ok := procAddr(f[1])
			if !ok || int(local.Port()) != port || local.Addr() != host && !local.Addr().IsUnspecified() {
				continue
			}
			state := "open"
			if network == "TCP" {
				state = tcpStates[f[3]]
			}
			state += " " + local.String()
			if remote, ok := procAddr(f[2]); ok && remote.Port() != 0 {
				state += " to " + remote.String()
			}
			said = append(said, state)
		}
	}
	return said
}

// procAddr reads an address as /proc/net/tcp has it: in hex, each four bytes as a number of this
// computer's, then the port.
func procAddr(s string) (netip.AddrPort, bool) {
	address, port, _ := strings.Cut(s, ":")
	b, err := hex.DecodeString(address)
	n, err2 := strconv.ParseUint(port, 16, 16)
	if err != nil || err2 != nil || len(b)%4 != 0 {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(b); i += 4 {
		binary.NativeEndian.PutUint32(b[i:], binary.BigEndian.Uint32(b[i:]))
	}
	addr, ok := netip.AddrFromSlice(b)
	return netip.AddrPortFrom(addr.Unmap(), uint16(n)), ok
}
