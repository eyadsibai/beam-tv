//go:build linux || darwin

package androidtv

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// ---------- power ----------

func TestPower_OnWhenOn(t *testing.T) {
	h := newTV(t)
	h.Beam("on").Want(0, "on\n", "")
	h.wantKeys()
}

func TestPower_OnFromStandby(t *testing.T) {
	// POWER toggles, so it's pressed only knowing the TV is in standby
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("on").Want(0, "on\n", "")
	h.wantKeys("POWER")
	if p := h.state().Power; p != "on" {
		t.Errorf("the TV is %s", p)
	}
}

func TestPower_TVOn(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("tv", "on").Want(0, "on\n", "")
	h.wantKeys("POWER")
}

func TestPower_Off(t *testing.T) {
	h := newTV(t)
	h.Beam("off").Want(0, "", "")
	h.wantKeys("POWER")
	if p := h.state().Power; p != "standby" {
		t.Errorf("the TV is %s", p)
	}
}

func TestPower_OffInStandbyPressesNothing(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("off").Want(0, "", "")
	h.wantKeys()
}

func TestPower_OnUnreachableOnThisMachine(t *testing.T) {
	// Wake-on-LAN for a TV at a loopback address would leave this machine: refused
	h := newTV(t)
	h.tv(line{host: nowhere})
	h.Beam("on").Want(1, "", errf("the TV at %s doesn't answer; it's on this machine, so there's nothing to wake "+
		"over the network", nowhere))
}

func TestPower_OnUnreachableNoMAC(t *testing.T) {
	h := newTV(t)
	h.tv(line{host: nowhere, noMAC: true})
	h.Beam("on").Want(1, "", errf("the TV doesn't answer and no MAC address is saved for Wake-on-LAN"))
}

func TestPower_OnUnreachableElsewhere(t *testing.T) {
	h := newTV(t)
	h.with("ANDROIDTV_HOST="+nowhere).Beam("on").Want(1, "", errf("the TV at %s doesn't answer, and Wake-on-LAN "+
		"needs its MAC address, which is only saved for the configured TV (ANDROIDTV_HOST points elsewhere)", nowhere))
}

func TestPower_OffUnreachable(t *testing.T) {
	h := newTV(t)
	h.tv(line{host: nowhere})
	h.Beam("off").WantMatch(1, "", notReachable(nowhere))
}

// ---------- volume ----------

func TestVolume(t *testing.T) {
	h := newTV(t)
	h.Beam("vol").Want(0, "25\n", "")
	h.Beam("tv", "vol").Want(0, "25\n", "")
	h.Beam("tv", "volume").Want(0, "25\n", "")
	h.wantKeys()
}

func TestVolume_NUp(t *testing.T) {
	h := newTV(t)
	h.Beam("vol", "30").Want(0, "30\n", "")
	h.wantKeys(slices.Repeat([]string{"VOLUME_UP"}, 5)...)
}

func TestVolume_NDown(t *testing.T) {
	h := newTV(t)
	h.Beam("vol", "22").Want(0, "22\n", "")
	h.wantKeys(slices.Repeat([]string{"VOLUME_DOWN"}, 3)...)
}

func TestVolume_NAlreadyThere(t *testing.T) {
	h := newTV(t)
	h.Beam("vol", "25").Want(0, "25\n", "")
	h.wantKeys()
}

func TestVolume_NToZero(t *testing.T) {
	// vol 0 goes all the way down
	h := newTV(t)
	h.sim.Set(to{"volume": 2})
	h.Beam("vol", "0").Want(0, "0\n", "")
	h.wantKeys("VOLUME_DOWN", "VOLUME_DOWN")
}

func TestVolume_NPastTheMax(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"volume": 97})
	h.Beam("vol", "150").Want(0, "100\n", "")
	h.wantKeys(slices.Repeat([]string{"VOLUME_UP"}, 3)...)
}

func TestVolume_NPastTheTVsOwnMax(t *testing.T) {
	// A TV whose volume goes to 60: vol 80 steps to 60, not past it
	h := newTV(t)
	h.sim.Set(to{"max": 60, "volume": 57})
	h.Beam("vol", "80").Want(0, "60\n", "")
	h.wantKeys(slices.Repeat([]string{"VOLUME_UP"}, 3)...)
}

// paced runs beam with these arguments, n keys, and is at least how long it took from the TV's
// first key to its last: what load can make longer, never shorter. It's timed from the last look
// that found beam not yet connected, which is before its first key (beam needs the volume the TV
// says once it's connected), to the first look that found the last key. Seeing a key late, the
// test or the simulator starved of the CPU, only adds to it; and so does beam's start, which
// isn't counted at all. (Timed from the first key the test saw, a first key seen late made the
// keys look closer together than they were: 2.6 s for 60 keys 60 ms apart, on a Mac runner.)
func (h *home) paced(n int, out string, args ...string) time.Duration {
	h.t.Helper()
	before := h.state().Connections
	since := time.Now()
	p := h.Start(args...)
	p.CloseInput()
	h.Until("beam to connect", func() bool {
		looked := time.Now()
		if h.state().Connections == before {
			since = looked
			return false
		}
		return true
	})
	h.Until(fmt.Sprintf("key %d", n), func() bool { return len(h.state().Keys) >= n })
	took := time.Since(since)
	p.Wait().Want(0, out, "")
	if got := len(h.state().Keys); got != n {
		h.t.Errorf("the TV got %d keys, want %d", got, n)
	}
	return took
}

func TestVolume_StepsArePaced(t *testing.T) {
	// 60 ms between volume steps: 59 gaps from the first to the last
	if took := newTV(t).paced(60, "85\n", "vol", "85"); took < 59*50*time.Millisecond {
		t.Errorf("60 steps took %v from the first to the last", took)
	}
}

func TestVolume_UpAndDown(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ arg, key string }{{"up", "VOLUME_UP"}, {"+", "VOLUME_UP"}, {"down", "VOLUME_DOWN"},
		{"-", "VOLUME_DOWN"}} {
		t.Run(c.arg, func(t *testing.T) {
			h := newTV(t)
			h.Beam("vol", c.arg).Want(0, "", "")
			h.wantKeys(c.key)
		})
	}
}

func TestVolume_NoLevel(t *testing.T) {
	// A TV that doesn't say its volume: ? and up/down only (it waits 2 s for it, as androidtv did)
	h := newTV(t)
	h.sim.Set(to{"volume": nil})
	h.Beam("vol").Want(0, "?\n", "")
	h.Beam("vol", "5").Want(1, "", errf("the TV didn't say its volume, so it can't be set to a number; use vol up / down"))
	h.Beam("vol", "up").Want(0, "", "")
	h.wantKeys("VOLUME_UP")
}

func TestVolume_BadArgument(t *testing.T) {
	h := newTV(t)
	h.Beam("vol", "loud").Want(1, "", errf("usage: rimokon tv vol [N|up|down]"))
	h.wantKeys()
}

func TestVolume_MuteAndUnmute(t *testing.T) {
	h := newTV(t)
	h.Beam("mute").Want(0, "", "")
	h.wantKeys("VOLUME_MUTE")
	if !h.state().Muted {
		t.Error("not muted")
	}
	h.Beam("mute").Want(0, "", "") // already muted: no second toggle
	h.wantKeys("VOLUME_MUTE")
	h.Beam("unmute").Want(0, "", "")
	h.wantKeys("VOLUME_MUTE", "VOLUME_MUTE")
	h.Beam("unmute").Want(0, "", "")
	h.wantKeys("VOLUME_MUTE", "VOLUME_MUTE")
	if h.state().Muted {
		t.Error("still muted")
	}
}

func TestVolume_MuteWhenTheTVDoesntSay(t *testing.T) {
	// Unknown: the key is pressed either way
	h := newTV(t)
	h.sim.Set(to{"volume": nil})
	h.Beam("mute").Want(0, "", "")
	h.Beam("unmute").Want(0, "", "")
	h.wantKeys("VOLUME_MUTE", "VOLUME_MUTE")
}

func TestVolume_Unreachable(t *testing.T) {
	h := newTV(t)
	h.tv(line{host: nowhere})
	h.Beam("vol").WantMatch(1, "", notReachable(nowhere))
}

// ---------- keys and inputs ----------

func TestKeys_SharedNames(t *testing.T) {
	h := newTV(t)
	h.Beam("key", "up", "OK", "back", "home", "volumeup", "red", "5", "playpause", "exit", "channelup").Want(0, "", "")
	h.wantKeys("DPAD_UP", "DPAD_CENTER", "BACK", "HOME", "VOLUME_UP", "PROG_RED", "5", "MEDIA_PLAY_PAUSE", "BACK",
		"CHANNEL_UP")
}

func TestKeys_AndroidNamesPassThrough(t *testing.T) {
	h := newTV(t)
	h.Beam("key", "KEYCODE_SETTINGS", "dpad_left", "channel_down", "keycode_tv_input_hdmi_3").Want(0, "", "")
	h.wantKeys("SETTINGS", "DPAD_LEFT", "CHANNEL_DOWN", "TV_INPUT_HDMI_3")
}

func TestKeys_ArePaced(t *testing.T) {
	// 120 ms after every key: 19 gaps from the first to the last
	if took := newTV(t).paced(20, "", append([]string{"key"}, slices.Repeat([]string{"up"}, 20)...)...); took < 19*95*time.Millisecond {
		t.Errorf("20 keys took %v from the first to the last", took)
	}
}

func TestKeys_Unknown(t *testing.T) {
	// Today: the keys before it go out, then it stops
	h := newTV(t)
	h.Beam("key", "up", "nonsense", "down").Want(1, "", errf("unknown key 'nonsense'"))
	h.wantKeys("DPAD_UP")
}

func TestKeys_None(t *testing.T) {
	h := newTV(t)
	h.Beam("key").Want(1, "", errf("usage: rimokon tv key UP|DOWN|ENTER|BACK|HOME|... (several allowed)"))
	h.wantKeys()
}

func TestKeys_Input(t *testing.T) {
	h := newTV(t)
	h.Beam("input").Want(0, "", "")
	h.Beam("input", "2").Want(0, "", "")
	h.Beam("tv", "hdmi", "4").Want(0, "", "")
	h.wantKeys("TV_INPUT", "TV_INPUT_HDMI_2", "TV_INPUT_HDMI_4")
}

func TestKeys_BadInput(t *testing.T) {
	h := newTV(t)
	for _, arg := range []string{"9", "0", "hdmi"} {
		h.Beam("input", arg).Want(1, "", errf("usage: rimokon tv input [1-4]"))
	}
	h.wantKeys()
}

func TestKeys_MediaKeys(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"play"}, {"pause"}, {"stop"}, {"ff"}, {"rew"}, {"tv", "next"}, {"tv", "prev"}} {
		h.Beam(args...).Want(0, "", "")
	}
	h.wantKeys("MEDIA_PLAY", "MEDIA_PAUSE", "MEDIA_STOP", "MEDIA_FAST_FORWARD", "MEDIA_REWIND", "MEDIA_NEXT",
		"MEDIA_PREVIOUS")
}

func TestKeys_Foreground(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "foreground").Want(0, launcher+"\n", "")
	h.sim.Set(to{"power": "standby"})
	h.Beam("tv", "foreground").Want(0, "\n", "")
}

func TestKeys_Host(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "host").Want(0, h.host+"\n", "")
	h.with("ANDROIDTV_HOST="+nowhere).Beam("tv", "host").Want(0, nowhere+"\n", "")
}

func TestKeys_ATVNameFirst(t *testing.T) {
	h := newTV(t)
	h.Beam("living", "key", "up").Want(0, "", "")
	h.Beam("liv", "vol").Want(0, "25\n", "")
	h.Beam("-t", "living", "key", "down").Want(0, "", "")
	h.wantKeys("DPAD_UP", "DPAD_DOWN")
}
