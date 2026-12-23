//go:build linux || darwin

package androidtv

import "testing"

func TestDocumentedInfoKeyCommands(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "key", "info").Want(0, "", "")
	h.wantKeys("DPAD_CENTER/1", "DPAD_CENTER/2")
	h.Beam("tv", "key", "KEYCODE_INFO").Want(0, "", "")
	h.wantKeys("DPAD_CENTER/1", "DPAD_CENTER/2", "INFO")
}
