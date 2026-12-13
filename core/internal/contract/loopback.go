//go:build linux || darwin

package contract

import (
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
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
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	Need(t, portsFree("127.0.0.1", ports), fmt.Sprintf("needs ports %v on 127.0.0.1, and they're taken", ports))
	return "127.0.0.1"
}

func portsFree(host string, ports []int) bool {
	for _, port := range ports {
		addr := fmt.Sprintf("%s:%d", host, port)
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return false
		}
		defer l.Close()
		u, err := net.ListenPacket("udp", addr)
		if err != nil {
			return false
		}
		defer u.Close()
	}
	return true
}
