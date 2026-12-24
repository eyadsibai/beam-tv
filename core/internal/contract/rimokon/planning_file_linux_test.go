//go:build linux

package rimokon

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// Stat can identify an existing special file before an open, avoiding the
// side effects of opening devices or FIFOs. A symlink to one counts too.
func TestCastPlanNeverOpensKnownFIFO(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	pipe := h.Path("pipe.mp4")
	must(t, syscall.Mkfifo(pipe, 0600))
	must(t, os.Symlink("pipe.mp4", h.Path("link.mp4")))
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	must(t, err)
	t.Cleanup(func() { must(t, syscall.Close(fd)) })
	_, err = syscall.InotifyAddWatch(fd, pipe, syscall.IN_OPEN)
	must(t, err)

	// Confirm the watch reports opening this FIFO, then drain that event.
	f, err := os.OpenFile(pipe, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	must(t, err)
	must(t, f.Close())
	var events [4096]byte
	n, err := syscall.Read(fd, events[:])
	must(t, err)
	if n <= 0 {
		t.Fatal("the FIFO watch did not report an intentional open")
	}

	for _, name := range []string{"pipe.mp4", "link.mp4"} {
		p := readCastPlan(t, h.Beam("cast", "--plan", "--json", h.Path(name)), 0)
		if p.Complete {
			t.Fatal("FIFO was considered complete")
		}
		n, err := syscall.Read(fd, events[:])
		if n > 0 || !errors.Is(err, syscall.EAGAIN) {
			t.Fatalf("planner opened an existing nonregular file (inotify bytes=%d error=%v)", n, err)
		}
	}
}
