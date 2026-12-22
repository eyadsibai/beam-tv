//go:build linux || darwin

package lg

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const tvCaps = `
[volume_limits]
timezone = "UTC"
[volume_limits.tv.living]
quiet_hours = [{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`

func TestVolumePolicyLGCommandsAndKeys(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	for _, args := range [][]string{{"vol", "26"}, {"tv", "vol", "26"}} {
		h.Beam(args...).WantMatch(1, "^$", ".*volume limit is 25 right now\n")
		h.wantVolume(12, false)
	}
	h.Beam("vol", "25").Want(0, "", "")
	h.Beam("vol", "up").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.Beam("key", "VOLUMEUP").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.wantVolume(25, false)
	h.Beam("key", "VOLUMEDOWN").Want(0, "", "")
	h.wantVolume(24, false)
	h.Beam("key", "VOLUMEUP").Want(0, "", "")
	h.wantVolume(25, false)
	h.sim.Set(to{"volume": 40, "muted": true})
	h.Beam("unmute").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.wantVolume(40, true)
	h.Beam("mute").Want(0, "", "")
	h.wantVolume(40, true)
	h.sim.Set(to{"muted": false})
	h.Beam("key", "MUTE").Want(0, "", "")
	h.wantVolume(40, true)
	h.Beam("key", "MUTE").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.wantVolume(40, true)
}

func TestVolumePolicyLGPipeAndTerminalKeepWorkingAfterRefusal(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	h.sim.Set(to{"volume": 25})
	p := h.pipe("tv").opened()
	p.send("key VOLUMEUP", "key LEFT")
	h.Until("volume refusal", func() bool { return strings.Contains(p.Err(), "lgtv pipe: key: volume limit is 25 right now\n") })
	h.Until("next key", func() bool { return slices.Contains(h.state().Keys, "LEFT") })
	h.wantVolume(25, false)
	p.CloseInput()
	p.want(0, "lgtv pipe: key: volume limit is 25 right now\n")
	term := h.KeysTerminal("tv", "remote")
	screenRemoteLine(h, term.Out, 0, screenRemotePrompt)
	term.Type("+")
	screenRemoteLine(h, term.Out, 0, "volume limit is 25 right now")
	term.Type("h")
	h.Until("remote still works", func() bool { return slices.Contains(h.state().Keys, "HOME") })
	h.wantVolume(25, false)
	term.Type("q")
	term.WantEnd(0)
}

func TestVolumePolicyAppStartupAndFailure(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps + "\napp_startup={netflix=20,amazon=30}")
	h.Beam("app", "Netflix").Want(0, "launched Netflix\n", "")
	h.wantVolume(20, false)
	h.baseWantApp("netflix")
	h.Beam("app", "prime").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.baseWantApp("netflix")
	h.wantVolume(20, false)
	h.sim.Set(to{"errors": to{"ssap://audio/setVolume": "401 denied"}})
	h.Beam("app", "netflix").WantMatch(1, "^$", ".*401 denied.*\n")
	if got := len(h.state().Launches); got != 1 {
		t.Fatalf("unsafe startup launched app: %d launches", got)
	}
	h.Beam("app", "youtube").Want(0, "launched YouTube\n", "")
	h.wantVolume(20, false)
}

func TestVolumePolicyScene(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	if err := os.MkdirAll(h.Path(scenes), 0700); err != nil {
		t.Fatal(err)
	}
	h.File(scenes+"/loud", "vol 40\n", 0o600)
	h.Beam("loud").WantMatch(1, "(?s).*", "(?s).*volume limit is 25 right now.*\n")
	h.wantVolume(12, false)
}

func TestVolumePolicyLGRetryReadsCurrentLimit(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.appendConfig(strings.ReplaceAll(tvCaps, "max=25", "max=40"))
	h.sim.Set(to{"power": "off"})
	h.with(noWOL).Beam("on").Want(0, woken, "")
	h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/setVolume": postWakeRefusal}})
	p := h.with("LGTV_DEBUG=1").start("vol", "35")
	h.Until("the refusal before retry", func() bool { return strings.Contains(p.Err(), "audio isn't ready yet") || p.Ended() })
	h.ConfigTOML("default='living'\n" + tvSettings("living", "lg", h.host, "mac='"+mac+"'") + tvCaps)
	h.sim.Set(to{"errors": to{}})
	p.Wait().WantMatch(1, "^$", "(?s).*volume limit is 25 right now.*\n")
	h.wantVolume(12, false)
}

func TestVolumePolicyLGPreservesMuteSupersession(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.appendConfig(tvCaps)
	h.sim.Set(to{"power": "off", "muted": true})
	h.with(noWOL).Beam("on").Want(0, woken, "")
	h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/setMute": postWakeRefusal}})
	older := h.with("LGTV_DEBUG=1").start("unmute")
	h.Until("unmute refused before retry", func() bool { return strings.Contains(older.Err(), "audio isn't ready yet") || older.Ended() })
	before := h.asked()
	newer := h.start("mute")
	// A new mute must note its intent even while the old request holds the
	// policy lock. Give the child a generous startup bound, then finish both.
	deadline := time.Now().Add(8 * time.Second)
	for h.asked() == before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h.asked() == before {
		t.Error("newer mute did not record its intent while policy lock was held")
	}
	h.sim.Set(to{"errors": to{}})
	older.Wait().WantMatch(1, "^$", "(?s).*superseded by a later mute/unmute.*\n")
	newer.Wait().Want(0, "", "")
	h.wantVolume(12, true)
}

// A pending guarded request may reserve a sequence before admission. The
// largest sequence (including reservations) witnesses that the later
// command reached the policy gate while the safe mute was retrying.
func (h *home) muteSequence() int64 {
	path := h.Path("state/beam/lg-" + h.host + ".want")
	data, _ := os.ReadFile(path)
	fields := strings.Fields(string(data))
	var n int64
	if len(fields) > 0 {
		n, _ = strconv.ParseInt(fields[0], 10, 64)
	}
	reserved, _ := os.ReadFile(path + ".seq")
	sequence, _ := strconv.ParseInt(strings.TrimSpace(string(reserved)), 10, 64)
	return max(n, sequence)
}

func TestVolumePolicyLGDeniedActionCannotCancelSafeMute(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		muted bool
	}{
		{"explicit unmute", []string{"unmute"}, false},
		{"raw toggle", []string{"key", "MUTE"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t)
			h.withMAC()
			h.appendConfig(tvCaps)
			h.sim.Set(to{"power": "off", "muted": tc.muted, "volume": 40})
			h.with(noWOL).Beam("on").Want(0, woken, "")
			h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/setMute": postWakeRefusal}})
			older := h.with("LGTV_DEBUG=1").start("mute")
			h.Until("mute refused before retry", func() bool { return strings.Contains(older.Err(), "audio isn't ready yet") || older.Ended() })
			before := h.muteSequence()
			newer := h.start(tc.args...)
			h.Until("later action reaches policy gate", func() bool { return h.muteSequence() > before || newer.Ended() })
			h.sim.Set(to{"errors": to{}})
			a, b := older.Wait(), newer.Wait()
			if b.Code == 0 || !strings.Contains(b.Err, "volume limit is 25 right now") {
				t.Errorf("unsafe action not refused: %+v", b)
			}
			if a.Code != 0 || !h.state().Muted {
				t.Errorf("denied action canceled safe mute: exit=%d err=%s muted=%t", a.Code, a.Err, h.state().Muted)
			}
		})
	}
}

func TestVolumePolicyLGAdmitsLaterSafeUnmuteInOrder(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.appendConfig(tvCaps)
	h.sim.Set(to{"power": "off", "muted": false, "volume": 12})
	h.with(noWOL).Beam("on").Want(0, woken, "")
	h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/setMute": postWakeRefusal}})
	holding := h.with("LGTV_DEBUG=1").start("mute")
	h.Until("mute refused before retry", func() bool { return strings.Contains(holding.Err(), "audio isn't ready yet") || holding.Ended() })
	before := h.muteSequence()
	unmute := h.start("unmute")
	h.Until("safe unmute reserves its order", func() bool { return h.muteSequence() > before || unmute.Ended() })
	h.sim.Set(to{"errors": to{}})
	// The admitted safe mute finishes, then the validated unmute takes effect.
	a, b := holding.Wait(), unmute.Wait()
	if a.Code != 0 || b.Code != 0 || h.state().Muted {
		t.Fatalf("admitted mute and unmute did not complete in order: %+v %+v muted=%t", a, b, h.state().Muted)
	}
}

func TestVolumePolicyLGLockUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name string
		held bool
	}{
		{"held", true}, {"unwritable", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t)
			h.appendConfig(tvCaps)
			path := h.Path("state/beam/volume-policy.lock")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.held {
				lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
				if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			h.sim.Set(to{"volume": 20, "muted": false})
			for _, args := range [][]string{{"mute"}, {"vol", "down"}} {
				p := h.start(args...)
				h.Within(8*time.Second, "safe command completes with lock unavailable", p.Ended)
				p.Wait().Want(0, "", "")
			}
			h.wantVolume(19, true)
			for _, args := range [][]string{{"unmute"}, {"vol", "up"}, {"key", "MUTE"}} {
				p := h.start(args...)
				h.Within(8*time.Second, "unsafe command refuses with lock unavailable", p.Ended)
				p.Wait().WantMatch(1, "^$", ".*volume policy lock.*\n")
			}
			h.wantVolume(19, true)
		})
	}
}

func TestVolumePolicyLGBadSequenceOutsideQuietHours(t *testing.T) {
	h := newTV(t)
	from := time.Now().UTC().Add(12 * time.Hour)
	h.appendConfig(fmt.Sprintf(`
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from=%q,to=%q,max=25}]
`, from.Format("15:04"), from.Add(time.Hour).Format("15:04")))
	h.sim.Set(to{"volume": 40, "muted": true})
	path := h.Path("state/beam/lg-" + h.host + ".want.seq")
	h.File("state/beam/lg-"+h.host+".want.seq", "broken", 0600)
	h.Beam("unmute").Want(0, "", "")
	h.wantVolume(40, false)
	data, err := os.ReadFile(path)
	if n, parseErr := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err != nil || parseErr != nil || n <= 0 {
		t.Errorf("sequence wasn't repaired: %q %v %v", data, err, parseErr)
	}
}
