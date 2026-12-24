//go:build linux || darwin

package androidtv

import (
	"strings"
	"syscall"
	"testing"
)

func TestAndroidEnhancedTerminalDropsLatePress(t *testing.T) {
	h := newTV(t)
	tm := h.With("RIMOKON_REMOTE_KEY_EVENTS=1", "BEAM_TEST_KEY_WAIT=0").Terminal("remote")
	tm.WaitRaw()
	tm.Type("\x1b[13;1:1u\x1b[13;1:2u\x1b[13;1:3u\x1b[104;1:1u\x1b[104;1:3u\x1b[109;1:1u")
	tm.Type("q")
	tm.WantEnd(0)
	tm.WaitFor("not sent, the TV is taking too long")
	h.wantKeys()
}

func TestAndroidPipeHoldReleasedOnSignal(t *testing.T) {
	h := newTV(t)
	p := h.started()
	p.send("hold HOME")
	h.Until("held Home", func() bool { return len(h.keys()) != 0 })
	p.Signal(syscall.SIGTERM)
	p.Wait()
	h.wantKeys("HOME/1", "HOME/2")
}

// Exercise native holds on the terminal's original simulated TV session.
func TestAndroidTerminalNativeHoldReleasesOnFocusLoss(t *testing.T) {
	h := newTV(t)
	tm := h.With("RIMOKON_REMOTE_KEY_EVENTS=1").Terminal("remote")
	tm.WaitRaw()
	tm.WaitFor("\x1b[>27u")
	// Real enhanced key events distinguish key-down/repeat/up; a repeat
	// starts the TV's long press without a preceding short OK.
	tm.Type("\x1b[13;1:1u\x1b[13;1:2u")
	h.Until("native OK start", func() bool { return len(h.keys()) >= 1 })
	h.wantKeys("DPAD_CENTER/1")
	tm.Type("\x1b[" + strings.Repeat("1", 300)) // malformed partial CSI
	tm.Type("\x1b[O")                           // terminal focus left the remote
	h.Until("native OK release", func() bool { return len(h.keys()) >= 2 })
	h.wantKeys("DPAD_CENTER/1", "DPAD_CENTER/2")
	// The stale release cannot tap OK; the next genuine short key works.
	tm.Type("\x1b[13;1:3u\x1b[104;1:1u\x1b[104;1:3u")
	h.Until("the next Home tap", func() bool { return len(h.keys()) >= 3 })
	h.wantKeys("DPAD_CENTER/1", "DPAD_CENTER/2", "HOME")
	tm.Type("\x1b[113;1:1u") // q
	tm.WantEnd(0)
	tm.WaitFor("\x1b[?1004l\x1b[<u")
}

func TestAndroidEnhancedTerminalCancelsBeforeTypingAndQuit(t *testing.T) {
	h := newTV(t)
	tm := h.With("RIMOKON_REMOTE_KEY_EVENTS=1").Terminal("remote")
	tm.WaitRaw()
	tm.WaitFor("\x1b[>27u")
	tm.Type("\x1b[1;1:1A\x1b[1;1:2A")
	h.Until("held up", func() bool { return len(h.keys()) >= 1 })
	tm.Type("\x1b[116;1:1;116u")
	tm.WaitFor("type (Enter sends, Esc cancels): ")
	h.Until("up released before typing", func() bool { return len(h.keys()) >= 2 })
	tm.Type("\x1b[116;1:2;116u\x1b[116;1:3u\x1b[97;1:1;97:769u\x1b[97;1:3u\x1b[13;1:1u\x1b[13;1:3u")
	h.Until("associated text sent", func() bool { return len(h.state().Edits) > 0 })
	h.wantTexts("a\u0301")
	tm.Type("\x1b[45;1:1u\x1b[45;1:2u\x1b[45;1:3u\x1b[109;1:1u\x1b[109;1:2u\x1b[109;1:3u\x1b[13;1:1u\x1b[13;1:2u")
	h.Until("discrete audio and held OK", func() bool { return len(h.keys()) >= 6 })
	tm.Type("\x1b[113;1:1u")
	tm.WantEnd(0)
	h.wantKeys("DPAD_UP/1", "DPAD_UP/2", "VOLUME_DOWN", "VOLUME_DOWN", "VOLUME_MUTE", "DPAD_CENTER/1", "DPAD_CENTER/2")
}

func TestAndroidRemoteHelpExplainsKeyUp(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"help", "remote"}, {"remote", "--help"}, {"help", "all"}} {
		r := h.Beam(args...)
		for _, want := range []string{"Android TV", "RIMOKON_REMOTE_KEY_EVENTS=1", "Kitty", "key-up", "taps"} {
			if r.Code != 0 || !strings.Contains(r.Out, want) {
				t.Errorf("%q exit %d, missing %q", args, r.Code, want)
			}
		}
	}
	h.wantKeys()
}

func TestAndroidTerminalModifiedReleaseAndSignal(t *testing.T) {
	h := newTV(t)
	tm := h.With("RIMOKON_REMOTE_KEY_EVENTS=1").Terminal("remote")
	tm.WaitRaw()
	tm.WaitFor("\x1b[>27u")
	// Shift changed while holding the arrow. Its release is still the
	// physical arrow's, and must work without a following key or timeout.
	tm.Type("\x1b[1;1:1B\x1b[1;1:2B\x1b[1;2:3B")
	h.Until("modified arrow release", func() bool { return len(h.keys()) >= 2 })
	h.wantKeys("DPAD_DOWN/1", "DPAD_DOWN/2")
	tm.Type("\x1b[104;1:1u\x1b[104;1:2u")
	h.Until("Home start", func() bool { return len(h.keys()) >= 3 })
	tm.Signal(syscall.SIGHUP)
	tm.WantEnd(-int(syscall.SIGHUP))
	h.wantKeys("DPAD_DOWN/1", "DPAD_DOWN/2", "HOME/1", "HOME/2")
}
