//go:build linux || darwin

package simtest

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// Turn lets a test that starts simulators run beside others. On Linux each simulator has an
// address of its own. Elsewhere there's only 127.0.0.1 for a TV's fixed ports, so such tests
// take turns: this one's, other packages' and the contract suites' (contract.Loopback, which
// has the same lock).
func Turn(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Parallel()
	}
	Alone(t)
}

// Alone is Turn for a test that can't run beside this package's others.
func Alone(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "linux" {
		return
	}
	lock, err := os.OpenFile(filepath.Join(os.TempDir(), fmt.Sprintf("beam-contract-%d.lock", os.Getuid())), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
}
