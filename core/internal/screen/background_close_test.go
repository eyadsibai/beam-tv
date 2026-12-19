package screen

import (
	"context"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

type backgroundTestTV struct {
	pretendTV
	target string
}

func (tv backgroundTestTV) BackgroundCloseTarget() (string, bool) { return tv.target, true }

func TestOffNeverClosesWithoutForegroundRestoreMarker(t *testing.T) {
	w, s, out := newWorld(t)
	s.TV = backgroundTestTV{pretendTV{w}, "android-test"}
	w.app, w.units[unit] = "moonlight", true
	if err := os.WriteFile(w.log, []byte("CLIENT CONNECTED\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Without a previous app, Home is the intended foreground restoration. Block
	// saving that intent, then exercise both of off's usual Close paths.
	if err := os.Mkdir(s.closedFile(), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := s.Run(context.Background(), []string{"off"}); code != 0 || slices.Contains(w.steps, "close moonlight") || w.units[unit] || !strings.Contains(out.String(), "couldn't put back") {
		t.Errorf("off without Home restore marker: exit %d, steps %v, units %v, output %q", code, w.steps, w.units, out)
	}
}

func TestBackgroundCloseIntentBelongsOnlyToItsTarget(t *testing.T) {
	w, s, out := newWorld(t)
	s.TV = backgroundTestTV{pretendTV{w}, "android-first"}
	first, _ := s.backgroundClose()
	if err := note(first, "yes"); err != nil {
		t.Fatal(err)
	}
	s.TV = backgroundTestTV{pretendTV{w}, "android-second"}
	w.app = "plex"
	if code := s.Run(context.Background(), []string{"off"}); code != 0 || slices.Contains(w.steps, "close moonlight") || w.app != "plex" || !exists(first) {
		t.Errorf("off on a different target: exit %d, steps %v, app %q, output %q", code, w.steps, w.app, out)
	}
	if code := again(s).Run(context.Background(), []string{"on"}); code != 0 || !exists(first) {
		t.Errorf("new stream on another target cleared the first target's intent: exit %d, output %q", code, out)
	}
}

func TestInterruptedOldOpenWaitsForTheNewStreamOwner(t *testing.T) {
	w, s, _ := newWorld(t)
	s.TV = backgroundTestTV{pretendTV{w}, "android-test"}
	w.app = "moonlight"
	s.opened, s.before = true, "netflix"
	s.mine = [2]time.Time{time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)}
	// Off has cleared the old stream; a new on holds the lock before writing its
	// stream. The interrupted old on must wait and recheck ownership before closing.
	dir, err := os.Open(s.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		s.stoppedAtTheTV(ctx)
		close(done)
	}()
	defer func() {
		_ = dir.Close()
		select {
		case <-done:
		case <-time.After(7 * time.Second):
			t.Error("the old command did not finish during cleanup")
		}
	}()
	deadline := time.After(2 * time.Second)
	for s.waits.Load() == nil {
		select {
		case <-done:
			t.Fatal("the interrupted old command finished before the new owner's lock was released")
		case <-deadline:
			t.Fatal("the old command did not start recovery")
		case <-time.After(time.Millisecond):
		}
	}
	if err := note(s.streamFile(), "HEADLESS-2"); err != nil {
		t.Fatal(err)
	}
	if err := note(s.runningFile(), "new stream"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the old command did not finish after the new owner released the lock")
	}
	pending, _ := s.backgroundClose()
	if slices.Contains(w.steps, "close moonlight") || slices.Contains(w.steps, "launch netflix") || exists(pending) || noted(s.streamFile()) != "HEADLESS-2" {
		t.Errorf("the old command altered the new stream: steps %v, pending %v", w.steps, exists(pending))
	}
}
