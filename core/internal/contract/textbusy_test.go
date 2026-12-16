//go:build linux || darwin

package contract

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
)

// A program the harness writes runs at once, however busy the other tests are forking: a
// child forked while the file is open for writing holds it open until it execs, and an exec
// of the file then fails with "text file busy" (ETXTBSY, golang/go#22315). The harness
// writes executables so that no fork can take their descriptor (#393).
func TestAProgramItWritesRunsWhileOthersFork(t *testing.T) {
	t.Parallel()
	h := New(t)
	stop := make(chan struct{})
	var forks sync.WaitGroup
	for range 8 {
		forks.Add(1)
		go func() {
			defer forks.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = exec.Command("true").Run() //nolint:errcheck // only the fork matters
			}
		}()
	}
	const tries = 400
	busy := 0
	var other error
	for i := range tries {
		name := fmt.Sprintf("prog%d", i)
		h.Stub(name, "exit 0")
		err := exec.Command(h.Path(filepath.Join("bin", name))).Run()
		if errors.Is(err, syscall.ETXTBSY) {
			busy++
		} else if err != nil && other == nil {
			other = err
		}
	}
	close(stop)
	forks.Wait()
	if busy > 0 {
		t.Errorf("%d of %d programs just written couldn't run: text file busy", busy, tries)
	}
	if other != nil {
		t.Errorf("a program just written: %v", other)
	}
}
