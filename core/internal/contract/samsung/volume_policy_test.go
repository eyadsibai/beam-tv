//go:build linux || darwin

package samsung

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestVolumePolicySamsung(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("default='living'\n[tv.living]\nkind='samsung'\nhost='" + h.host + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	h.Beam("vol", "26").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.Beam("vol", "25").Want(0, "", "")
	h.Beam("vol", "up").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.Beam("key", "KEY_VOLUP").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.Beam("key", "--hold", "300ms", "VOLUMEUP").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.wantKeys()
	if got := h.state().Volume; got != 25 {
		t.Fatalf("volume = %d", got)
	}
	h.sim.Set(to{"volume": 40, "muted": true})
	h.Beam("unmute").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	if !h.state().Muted {
		t.Fatal("unmuted above cap")
	}
	h.Beam("vol", "down").Want(0, "", "")
	h.wantKeys("KEY_VOLDOWN")
}

func TestVolumePolicySamsungInvalidLevel(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"volume": 101, "muted": true})
	// Preserve the old display projection with no policy.
	h.Beam("vol").Want(0, "100\n", "")
	h.ConfigTOML("default='living'\n[tv.living]\nkind='samsung'\nhost='" + h.host + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=100},{from="12:00",to="00:00",max=100}]
`)
	h.Beam("unmute").WantMatch(1, "^$", ".*without a known level.*\n")
	if !h.state().Muted {
		t.Fatal("invalid level allowed unmute")
	}
}

const reviewCaps = `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`

func (h *home) volumePolicyConfig(policy string) {
	h.ConfigTOML("default='living'\n[tv.living]\nkind='samsung'\nhost='" + h.host + "'\n" + policy)
}
func TestVolumePolicySamsungRechecksAfterPairing(t *testing.T) {
	h := newUnpaired(t)
	h.sim.Set(to{"volume": 20, "muted": true, "pairing_delay_ms": 2000})
	h.volumePolicyConfig(reviewCaps)
	p := h.Start("key", "MUTE")
	h.Until("pairing prompt before mute key", func() bool { return h.state().Prompts > 0 || p.Ended() })
	h.volumePolicyConfig(strings.ReplaceAll(reviewCaps, "max=25", "max=10"))
	p.Wait().WantMatch(1, "(?s).*", "(?s).*volume limit is 10 right now.*\n")
	h.wantKeys()
	if !h.state().Muted {
		t.Fatal("mute toggle exceeded the new cap")
	}
}
func TestVolumePolicySamsungHoldCannotCrossQuietBoundary(t *testing.T) {
	h := newTV(t)
	from := time.Now().UTC().Add(time.Hour).Format("15:04")
	to := time.Now().UTC().Add(2 * time.Hour).Format("15:04")
	h.volumePolicyConfig(fmt.Sprintf(`
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from=%q,to=%q,max=25}]
`, from, to))
	h.Beam("key", "--hold", "300ms", "VOLUMEUP").WantMatch(1, "^$", ".*volume limit.*hold.*\n")
	h.wantKeys()
}
func TestVolumePolicySamsungTerminalContinues(t *testing.T) {
	h := newTV(t)
	h.volumePolicyConfig(reviewCaps)
	h.sim.Set(to{"volume": 25})
	tm := h.Terminal("remote")
	tm.WaitFor("q quit\r\n")
	tm.WaitRaw()
	tm.Type("+")
	tm.WaitFor("volume limit is 25 right now")
	tm.Type("-")
	h.Until("safe volume down", func() bool { return len(h.state().Keys) > 0 })
	tm.Type("h")
	h.Until("safe home key", func() bool { return len(h.state().Keys) > 1 })
	tm.Type("q")
	tm.WantEnd(0)
	h.wantKeys("KEY_VOLDOWN", "KEY_HOME")
}

func TestVolumePolicySamsungRejectsFutureHoldBeforePairing(t *testing.T) {
	h := newUnpaired(t)
	now := time.Now().UTC()
	h.volumePolicyConfig(fmt.Sprintf(`
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from=%q,to=%q,max=25}]
`, now.Add(time.Hour).Format("15:04"), now.Add(2*time.Hour).Format("15:04")))
	h.Beam("key", "--hold", "300ms", "VOLUMEUP").WantMatch(1, "^$", ".*volume limit.*hold.*\n")
	h.wantPrompts(0)
	h.wantKeys()
}

func TestVolumePolicySamsungLockUnavailable(t *testing.T) {
	h := newTV(t)
	h.volumePolicyConfig(reviewCaps)
	if err := os.MkdirAll(h.Path("state/beam", (device.AudioTarget{Output: "tv", Info: device.Info{Kind: "samsung", Host: h.host}}).PolicyLockNames(t.Context())[0]), 0700); err != nil {
		t.Fatal(err)
	}
	h.sim.Set(to{"volume": 20, "muted": false})
	h.Beam("vol", "down").Want(0, "", "")
	h.Beam("mute").Want(0, "", "")
	for _, args := range [][]string{{"vol", "up"}, {"unmute"}, {"key", "MUTE"}} {
		h.Beam(args...).WantMatch(1, "^$", ".*volume policy lock.*\n")
	}
	h.wantKeys("KEY_VOLDOWN")
	if !h.state().Muted {
		t.Fatal("mute not applied")
	}
}

// The remote asks for the level over DLNA, not on its own connection. Once that's gone, a volume
// key ends the remote as any other key does, instead of being refused for good (#839).
func TestVolumePolicySamsungTerminalEndsWhenTheTVIsGone(t *testing.T) {
	for name, tc := range map[string]struct{ before, key, says string }{
		"volume up": {"h", "+", "Connection to remote host was lost."},
		"mute":      {"h", "m", "Connection to remote host was lost."},
		// It connects at its first key
		"volume up first": {"", "+", "not reachable. Is it on? Try: rimokon on"},
		"mute first":      {"", "m", "not reachable. Is it on? Try: rimokon on"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTV(t)
			h.volumePolicyConfig(reviewCaps)
			tm := h.Terminal("remote")
			tm.WaitFor("q quit\r\n")
			tm.WaitRaw()
			if tc.before != "" {
				tm.Type(tc.before)
				h.Until("the key before", func() bool { return len(h.state().Keys) > 0 })
			}
			if err := h.sim.Close(); err != nil {
				t.Fatal(err)
			}
			tm.Type(tc.key)
			tm.WantEnd(1)
			if s := tm.Screen(); !strings.Contains(s, tc.says) || strings.Contains(s, "volume limit") {
				t.Errorf("the terminal shows %q", s)
			}
		})
	}
}

// With the connection still there, the TV is too: a level it doesn't say is refused, and the
// remote goes on.
func TestVolumePolicySamsungTerminalRefusesWithoutALevel(t *testing.T) {
	h := newTV(t)
	h.volumePolicyConfig(reviewCaps)
	tm := h.Terminal("remote")
	tm.WaitFor("q quit\r\n")
	tm.WaitRaw()
	h.sim.Set(to{"fault": "no"})
	for n, key := range []string{"+", "m"} { // before it's connected, and after
		tm.Type(key)
		h.Until("a refusal", func() bool {
			return strings.Count(tm.Screen(), "volume limit is 25 right now; can't safely increase or unmute without a known level") > n
		})
		tm.Type("h")
		h.Until("the home key", func() bool { return len(h.state().Keys) > n })
	}
	tm.Type("q")
	tm.WantEnd(0)
	h.wantKeys("KEY_HOME", "KEY_HOME")
}

// saving leaves the config as an editor may for a moment while it saves it.
func (h *home) saving(how string) {
	h.t.Helper()
	h.ConfigTOML("")
	if how == "missing" {
		if err := os.Remove(h.Path("config/beam/config.toml")); err != nil {
			h.t.Fatal(err)
		}
	}
}

// An open remote keeps its limits while the config is being saved (#752).
func TestVolumePolicySamsungTerminalKeepsItsLimitWhileTheConfigIsSaved(t *testing.T) {
	for _, how := range []string{"missing", "empty"} {
		t.Run(how, func(t *testing.T) {
			h := newTV(t)
			h.volumePolicyConfig(reviewCaps)
			h.sim.Set(to{"volume": 40, "muted": true})
			tm := h.Terminal("remote")
			tm.WaitFor("q quit\r\n")
			tm.WaitRaw()
			h.saving(how)
			tm.Type("+")
			tm.WaitFor("volume limit is 25 right now")
			tm.Type("m")
			tm.Type("h")
			h.Until("the home key", func() bool { return len(h.state().Keys) > 0 })
			tm.Type("q")
			tm.WantEnd(0)
			h.wantKeys("KEY_HOME")
			if st := h.state(); st.Volume != 40 || !st.Muted {
				t.Errorf("volume %d, muted %v", st.Volume, st.Muted)
			}
		})
	}
}

// One command looks at the limits again once the TV has let it in: at those it began with, though
// the config is being saved by then.
func TestVolumePolicySamsungOneCommandKeepsItsLimitWhilePairing(t *testing.T) {
	for _, how := range []string{"missing", "empty"} {
		t.Run(how, func(t *testing.T) {
			h := newUnpaired(t)
			h.sim.Set(to{"volume": 20, "muted": true, "pairing_delay_ms": 2000})
			h.volumePolicyConfig(reviewCaps)
			p := h.Start("key", "MUTE")
			h.Until("pairing prompt before mute key", func() bool { return h.state().Prompts > 0 || p.Ended() })
			h.sim.Set(to{"volume": 40})
			h.saving(how)
			p.Wait().WantMatch(1, "(?s).*", "(?s).*volume limit is 25 right now.*\n")
			h.wantKeys()
			if !h.state().Muted {
				t.Error("unmuted above the limit")
			}
		})
	}
}
