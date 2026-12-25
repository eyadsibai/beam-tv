//go:build linux || darwin

package androidtv

import (
	"syscall"
	"testing"
)

func TestAndroidNativeHoldSeparatesLongPressFromTap(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "key", "--hold", "300ms", "HOME").Want(0, "", "")
	h.Beam("tv", "key", "ENTER").Want(0, "", "")
	h.wantKeys("HOME/1", "HOME/2", "DPAD_CENTER")
	if keys := h.state().Keys; len(keys) >= 2 && keys[1].At-keys[0].At < .2 {
		t.Errorf("Home held only %.3fs, want about 300ms", keys[1].At-keys[0].At)
	}
}

func TestAndroidNativeHoldReleasesOnCancel(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			h := newTV(t)
			p := h.Start("tv", "key", "--hold", "30s", "ENTER")
			p.CloseInput()
			h.Until("the long key start", func() bool { return len(h.keys()) > 0 || p.Ended() })
			if p.Ended() {
				r := p.Wait()
				t.Fatalf("hold ended before press: exit %d, stderr %q", r.Code, r.Err)
			}
			h.wantKeys("DPAD_CENTER/1")
			p.Signal(sig)
			p.Wait().Want(-int(sig), "", "")
			h.wantKeys("DPAD_CENTER/1", "DPAD_CENTER/2")
		})
	}
}

func TestAndroidNativeHoldRefusesNonNavigationKey(t *testing.T) {
	h := newTV(t)
	// An unbounded native volume-up repeat or toggle must not bypass audio
	// policy. Numeric and Android-prefixed spellings are the same key.
	for _, key := range []string{"VOLUMEUP", "KEYCODE_VOLUME_UP", "MUTE", "POWER"} {
		r := h.Beam("tv", "key", "--hold", "300ms", key)
		if r.Code != 2 || r.Out != "" {
			t.Errorf("%s: exit %d, stdout %q; want exit 2", key, r.Code, r.Out)
		}
	}
	h.wantKeys()
}
