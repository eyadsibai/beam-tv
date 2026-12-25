//go:build linux || darwin

package androidtv

import (
	"slices"
	"syscall"
	"testing"
	"time"
)

// The pipe advertises its native keys in the ready event.
// Hold and release are actions on the same connection, including EOF cleanup.
func TestAndroidPipeNativeHoldReleasesOnEOF(t *testing.T) {
	h := newTV(t)
	p := h.started()
	p.send("hold ENTER", "release ENTER", "hold HOME")
	if err := p.finish(); err != "" {
		t.Errorf("pipe stderr %q", err)
	}
	h.wantKeys("DPAD_CENTER/1", "DPAD_CENTER/2", "HOME/1", "HOME/2")
}

func TestAndroidPipeHoldReplacementAndStaleRelease(t *testing.T) {
	h := newTV(t)
	p := h.started()
	p.send("hold ENTER", "hold HOME", "release ENTER", "release HOME", "hold UP", "key BACK", "release UP")
	if err := p.finish(); err != "" {
		t.Errorf("pipe stderr %q", err)
	}
	h.wantKeys("DPAD_CENTER/1", "DPAD_CENTER/2", "HOME/1", "HOME/2", "DPAD_UP/1", "DPAD_UP/2", "BACK")
}

// A remote window that closes stops its pipe with a signal, maybe before the pipe read its release.
func TestAndroidPipeHoldEndsWhenItsStopped(t *testing.T) {
	h := newTV(t)
	p := h.started()
	p.send("hold ENTER")
	h.Within(20*time.Second, "OK is held", func() bool { return slices.Contains(h.keys(), "DPAD_CENTER/1") })
	p.Signal(syscall.SIGTERM)
	p.Wait()
	h.wantKeys("DPAD_CENTER/1", "DPAD_CENTER/2")
}
