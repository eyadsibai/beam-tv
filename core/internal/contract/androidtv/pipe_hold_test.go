//go:build linux || darwin

package androidtv

import "testing"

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
