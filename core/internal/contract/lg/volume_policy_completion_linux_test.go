//go:build linux

package lg

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestVolumePolicyLGLaterKeyMuteSurvivesFailedCompletionMarker(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	h.sim.Set(to{"volume": 12, "muted": false})
	unlockTV := h.lock()
	defer unlockTV()
	policy, err := os.OpenFile(h.policyLockPath(), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer policy.Close()
	if err := syscall.Flock(int(policy.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	before := h.muteSequence()
	older := h.start("unmute")
	path := h.Path("state/beam/lg-" + h.host + ".want")
	// It writes its place in the order down before it lets go of that file: stopped in between, it
	// would keep the file locked for the later key.
	h.Within(5*time.Second, "older unmute reserves before policy lock", func() bool {
		return h.muteSequence() > before && !locked(path) || older.Ended()
	})
	if older.Ended() {
		t.Fatal("older unmute ended before reservation")
	}
	h.signal(older, "older unmute", syscall.SIGSTOP)
	h.Within(time.Second, "older process stopped", func() bool {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", older.PID()))
		return strings.Contains(string(b), "State:\tT")
	})
	if err := syscall.Flock(int(policy.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	newer := h.startAsked("key", "MUTE")
	intent, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer intent.Close()
	h.Within(5*time.Second, "later key admitted", func() bool { return syscall.Flock(int(intent.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil })
	marker := filepath.Join(path+".sent", fmt.Sprintf("%d.%d", h.asked(), newer.PID()))
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	unlockTV()
	h.Within(5*time.Second, "later key mute completes", newer.Ended)
	newer.Wait().Want(0, "", "")
	h.wantMuted(true)
	data, err := os.ReadFile(path)
	if err != nil || !strings.HasSuffix(string(data), " toggle-mute\n") {
		t.Fatalf("expected admitted key toggle: %q %v", data, err)
	}
	if err := syscall.Flock(int(intent.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	h.signal(older, "older unmute", syscall.SIGCONT)
	older.Wait().Want(0, "", "")
	h.wantMuted(true)
}

// locked says whether another process has the file at path locked.
func locked(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil
}
