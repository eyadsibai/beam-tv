//go:build linux || darwin

package speakers

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/denonavr"
	"github.com/eyadsibai/rimokon/core/internal/sim/roku"
)

func newDenon(t *testing.T) (*contract.Home, *denonavr.Sim, string) {
	t.Helper()
	h := contract.New(t)
	sim, err := denonavr.Start(denonavr.Options{})
	must(t, err)
	t.Cleanup(sim.Close)
	table := speakerTable("avr", "denon-avr", sim.Host(), fmt.Sprintf("port = %d", sim.Port()))
	h.ConfigTOML(table)
	return h, sim, table
}

// A TV may only know how to step its volume. Linking an AVR gives that
// room a native dB target, without redirecting the remote's TV keys.
func TestRokuAndAVRShareARoom(t *testing.T) {
	h, receiver, speakers := newDenon(t)
	tv, err := roku.Start(roku.Options{Host: receiver.Host(), Port: roku.FreePort, SSDPPort: roku.FreePort})
	must(t, err)
	t.Cleanup(func() { must(t, tv.Close()) })
	h.ConfigTOML(fmt.Sprintf("default='box'\n[tv.box]\nkind='roku'\nhost='%s'\napi_port=%d\nspeaker='avr'\n", tv.Host(), tv.Port()) + speakers)
	before := tv.State()
	h.Beam("vol", "-30.5dB").Want(0, "", "")
	want(t, "the linked receiver's half-step", receiver.State().Volume, 99)
	if got := tv.State(); len(got.Keys) != len(before.Keys) || got.Volume != before.Volume {
		t.Fatal("a receiver level was sent to the TV")
	}
	h.Beam("key", "home").Want(0, "", "")
	if got := tv.State().Keys; len(got) != len(before.Keys)+1 || got[len(got)-1] != "Home" {
		t.Fatalf("the linked TV didn't receive its own key: %v", got)
	}
}

func TestDenonDecibelsAndNativeControls(t *testing.T) {
	h, sim, _ := newDenon(t)
	h.Beam("vol").Want(0, "-34.5 dB\n", "")
	for _, invalid := range []string{"25", "0", "-35", "-80dB", "18.5dB", "-34.3dB", "NaNdB", "1e1dB"} {
		before := len(sim.State().Calls)
		got := h.Beam("vol", invalid)
		if got.Code != 2 || !strings.Contains(got.Err, "dB") || len(sim.State().Calls) != before {
			t.Errorf("ambiguous or invalid volume %q accepted: %+v", invalid, got)
		}
	}
	h.Beam("vol", "-30.5dB").Want(0, "", "")
	want(t, "set -30.5 dB", sim.State().Volume, 99)
	h.Beam("vol", "up").Want(0, "", "")
	want(t, "step up", sim.State().Volume, 100)
	h.Beam("vol", "down").Want(0, "", "")
	want(t, "step down", sim.State().Volume, 99)
	h.Beam("mute").Want(0, "", "")
	want(t, "mute", sim.State().Muted, true)
	h.Beam("unmute").Want(0, "", "")
	want(t, "unmute", sim.State().Muted, false)
	h.Beam("speaker", "input", "TV").Want(0, "", "")
	want(t, "input", sim.State().Input, "TV")
	h.Beam("speaker", "mode", "STEREO").Want(0, "", "")
	h.Beam("speaker", "mode", "DIRECT").Want(0, "", "")
	want(t, "mode", sim.State().Mode, "DIRECT")
	h.Beam("speaker", "power", "off").Want(0, "", "")
	want(t, "standby", sim.State().Power, false)
	h.Beam("speaker", "power", "on").Want(0, "", "")
	want(t, "power", sim.State().Power, true)
	h.Beam("vol", "min").Want(0, "", "")
	h.Beam("vol").Want(0, "minimum\n", "")
	want(t, "pacing", sim.State().Dropped, 0)
}

func TestDenonStatusDoesNotInventAPercentage(t *testing.T) {
	h, sim, _ := newDenon(t)
	status := func() map[string]any {
		r := h.Beam("status", "--json")
		if r.Code != 0 || r.Err != "" {
			t.Fatalf("status: %+v", r)
		}
		var body map[string]json.RawMessage
		must(t, json.Unmarshal([]byte(r.Out), &body))
		var sp map[string]any
		must(t, json.Unmarshal(body["speaker"], &sp))
		return sp
	}
	st := status()
	for key, value := range map[string]any{"id": "avr", "kind": "denon-avr", "volume": nil, "volume_db": -34.5, "reachable": true, "can_play_pause": false, "power": "on", "input": "CD", "sound_mode": "STEREO"} {
		if got := st[key]; got != value {
			t.Errorf("speaker.%s = %v, want %v", key, got, value)
		}
	}
	s := sim.State()
	s.Volume = 0
	sim.Set(s)
	st = status()
	if st["volume_db"] != nil || st["volume_minimum"] != true || st["reachable"] != true {
		t.Errorf("minimum volume: %+v", st)
	}
	if r := h.Beam("status"); r.Code != 0 || !strings.Contains(r.Out, "denon-avr: volume minimum") {
		t.Errorf("text status: %+v", r)
	}
}

func TestDenonMalformedAndRefusedReplies(t *testing.T) {
	h, sim, _ := newDenon(t)
	sim.Reply("MV?", "MV999\r")
	if got := h.Beam("vol"); got.Code != 1 || got.Out != "" || !strings.Contains(got.Err, "volume") {
		t.Errorf("malformed volume accepted: %+v", got)
	}
	sim.Reply("MV?", "MV455\r")
	sim.Reply("MV495", "MV455\r")
	if got := h.Beam("vol", "-30.5dB"); got.Code != 1 || got.Out != "" {
		t.Errorf("wrong confirmation accepted: %+v", got)
	}
	sim.Busy(true)
	got := h.Beam("mute")
	if got.Code != 1 || !strings.Contains(got.Err, "IP Control") || !strings.Contains(got.Err, "client") {
		t.Errorf("busy receiver diagnostic: %+v", got)
	}
}

func TestDenonMalformedInputAndModeAreNotReported(t *testing.T) {
	h, sim, _ := newDenon(t)
	sim.Reply("SI?", "SIunexpected=private-value\r")
	sim.Reply("MS?", "MS\x1b[31mred\r")
	r := h.Beam("status", "--json")
	if r.Code != 0 || r.Err != "" || strings.Contains(r.Out, "private-value") || !strings.Contains(r.Out, `"sound_mode": ""`) {
		t.Errorf("unrecognized receiver reply reached status: %+v", r)
	}
	if !strings.Contains(r.Out, `"volume_db": -34.5`) || !strings.Contains(r.Out, `"input": ""`) {
		t.Errorf("invalid input or mode lost valid volume: %s", r.Out)
	}
}

func TestDenonTVWakeIsOptInAndLeavesReceiverOnWhenTVOff(t *testing.T) {
	h := newHome(t).with("BEAM_TEST_NO_WOL=1")
	sim, err := denonavr.Start(denonavr.Options{})
	must(t, err)
	t.Cleanup(sim.Close)
	table := speakerTable("avr", "denon-avr", sim.Host(), fmt.Sprintf("port = %d", sim.Port()))
	configure := func(opt string) {
		h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '" + h.tvHost + "'\nmac = 'aa:bb:cc:dd:ee:ff'\nspeaker = 'avr'\n" + opt + "\n" + table)
	}
	off := sim.State()
	off.Power = false
	sim.Set(off)
	configure("")
	h.Beam("on").WantMatch(0, ".*\n", "")
	if got := sim.State(); got.Power || len(got.Calls) != 0 {
		t.Fatalf("receiver contacted without opt-in: %+v", got)
	}
	configure("speaker_power = true\nspeaker_input = 'TV'")
	h.Beam("on").WantMatch(0, ".*\n", "")
	if got := sim.State(); !got.Power || got.Input != "TV" {
		t.Fatalf("linked wake did not reach receiver: %+v", got)
	}
	// A repeated wake is permitted by the opt-in, but no one-shot wake
	// authorizes standby at a later time.
	h.Beam("on").WantMatch(0, ".*\n", "")
	before := len(sim.State().Calls)
	h.Beam("off").Want(0, "", "")
	want(t, "linked receiver stays on", sim.State().Power, true)
	want(t, "TV off made no receiver requests", len(sim.State().Calls), before)
	h.Beam("-s", "=avr", "speaker", "power", "off").Want(0, "", "")
	want(t, "explicit receiver standby", sim.State().Power, false)
	h.tv.Set(to{"power": "Active"})
	active := sim.State()
	active.Power = true
	active.Input = "CD"
	sim.Set(active)
	h.Beam("on").WantMatch(0, ".*\n", "")
	want(t, "switch an already-on receiver", sim.State().Input, "TV")
	before = len(sim.State().Calls)
	h.Beam("off").Want(0, "", "")
	want(t, "receiver already on stays on", sim.State().Power, true)
	want(t, "TV off made no receiver requests", len(sim.State().Calls), before)
	h.tv.Set(to{"power": "Active"})
	off.Input = "CD"
	sim.Set(off)
	sim.Reply("SITV", "")
	r := h.Beam("on")
	if r.Code != 1 || !sim.State().Power {
		t.Errorf("failed input switch did not report the partial wake: %+v, %+v", r, sim.State())
	}
	before = len(sim.State().Calls)
	h.Beam("off").Want(0, "", "")
	want(t, "partially woken receiver stays on", sim.State().Power, true)
	want(t, "TV off made no receiver requests", len(sim.State().Calls), before)
}

func TestDenonLinkedAudioAndPowerIgnoreSpeakerOverride(t *testing.T) {
	h := newHome(t).with("BEAM_TEST_NO_WOL=1")
	linked, err := denonavr.Start(denonavr.Options{})
	must(t, err)
	t.Cleanup(linked.Close)
	other, err := denonavr.Start(denonavr.Options{})
	must(t, err)
	t.Cleanup(other.Close)
	for _, s := range []*denonavr.Sim{linked, other} {
		st := s.State()
		st.Power = false
		s.Set(st)
	}
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '" + h.tvHost + "'\nmac = 'aa:bb:cc:dd:ee:ff'\nspeaker = 'avr'\nspeaker_power = true\nspeaker_input = 'TV'\n" +
		speakerTable("avr", "denon-avr", linked.Host(), fmt.Sprintf("port = %d", linked.Port())) +
		speakerTable("other", "denon-avr", other.Host(), fmt.Sprintf("port = %d", other.Port())))
	h.Beam("vol").Want(0, "-34.5 dB\n", "")
	h.Beam("mute").Want(0, "", "")
	want(t, "linked mute", linked.State().Muted, true)
	want(t, "linked receiver was not woken by audio", linked.State().Power, false)
	want(t, "other speaker untouched", len(other.State().Calls), 0)
	h.Beam("-s", "=other", "on").WantMatch(0, ".*\n", "")
	want(t, "linked receiver", linked.State().Power, true)
	want(t, "explicit speaker override cannot redirect a TV power link", len(other.State().Calls), 0)
	before := len(linked.State().Calls)
	h.Beam("-s", "=other", "off").Want(0, "", "")
	want(t, "linked receiver stays on", linked.State().Power, true)
	want(t, "linked receiver not contacted by TV off", len(linked.State().Calls), before)
	want(t, "other receiver never contacted", len(other.State().Calls), 0)
}

// A percentage limit cannot be enforced by interpreting it as an MV number.
func TestAVRPercentageCapDoesNotAllowANativeRaise(t *testing.T) {
	h, sim, table := newDenon(t)
	h.ConfigTOML(table + strings.ReplaceAll(speakerCaps, "speaker.arc", "speaker.avr"))
	for _, cmd := range [][]string{{"vol", "up"}, {"vol", "-12.5dB"}, {"unmute"}} {
		before := len(sim.State().Calls)
		r := h.Run("rimokon", cmd...)
		if r.Code == 0 || !strings.Contains(r.Err, "volume limit") || !strings.Contains(r.Err, "dB") || len(sim.State().Calls) != before {
			t.Errorf("%s: unsafe percentage control, exit %d, stderr %q, calls %v", cmd, r.Code, r.Err, sim.State().Calls[before:])
		}
	}
	h.Run("rimokon", "vol", "down").Want(0, "", "")
	want(t, "reduction", sim.State().Volume, 90)
	h.Run("rimokon", "mute").Want(0, "", "")
	want(t, "safe mute", sim.State().Muted, true)
}

func TestDenonPlansUseOnlyTheSelectedReceiver(t *testing.T) {
	h, sim, table := newDenon(t)
	for _, args := range [][]string{{"vol", "-35.5dB"}, {"speaker", "input", "TV"}, {"speaker", "power", "off"}} {
		r := h.Beam(append([]string{"explain", "--json"}, args...)...)
		if r.Code != 0 || !strings.Contains(r.Out, "denon-avr") || !strings.Contains(r.Out, "supported") {
			t.Errorf("%v: %d %s %s", args, r.Code, r.Out, r.Err)
		}
	}
	h.ConfigTOML(table + speakerTable("second", "denon-avr", sim.Host(), fmt.Sprintf("port = %d", sim.Port())))
	r := h.Beam("speaker", "power", "off")
	if r.Code == 0 || !strings.Contains(r.Err, "-s") || len(sim.State().Calls) != 0 {
		t.Fatalf("ambiguous power chose a receiver: %d %s %v", r.Code, r.Err, sim.State().Calls)
	}
}

func TestReceiverPositiveDBNeedsExplicitPlus(t *testing.T) {
	h, sim, table := newDenon(t)
	tv, err := roku.Start(roku.Options{Host: sim.Host(), Port: roku.FreePort, SSDPPort: roku.FreePort})
	must(t, err)
	t.Cleanup(func() { must(t, tv.Close()) })
	h.ConfigTOML(fmt.Sprintf("default='box'\n[tv.box]\nkind='roku'\nhost='%s'\napi_port=%d\nspeaker='avr'\n", tv.Host(), tv.Port()) + table)
	for _, args := range [][]string{
		{"vol", "5dB"}, {"-s", "avr", "vol", "15dB"}, {"-t", "box", "volume", "0.5dB"},
		{"explain", "vol", "5dB"}, {"explain", "--json", "-s", "avr", "vol", "5dB"},
	} {
		before := len(sim.State().Calls)
		result := h.Run("rimokon", args...)
		n := strings.TrimSuffix(args[len(args)-1], "dB")
		hint := fmt.Sprintf("above 0 dB needs a plus: vol +%sdB (did you mean -%sdB?)", n, n)
		if result.Code != 2 || !strings.Contains(result.Err+result.Out, hint) || len(sim.State().Calls) != before {
			t.Errorf("%v: code %d, output %q, receiver calls %v", args, result.Code, result.Err+result.Out, sim.State().Calls[before:])
		}
	}
	for _, tc := range []struct {
		arg   string
		level int
	}{{"+5dB", 170}, {"0dB", 160}, {"-0dB", 160}, {"0.0dB", 160}, {"-5dB", 150}} {
		h.Run("rimokon", "-s", "avr", "vol", tc.arg).Want(0, "", "")
		want(t, tc.arg, sim.State().Volume, tc.level)
	}
}

func TestSceneRefusesUnsignedPositiveDBBeforeFirstStep(t *testing.T) {
	h, sim, _ := newDenon(t)
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	for _, line := range []string{"vol 5dB", "-s avr volume 5dB"} {
		h.File("config/beam/scenes/movie", "mute\n"+line+"\n", 0o600)
		r := h.Run("rimokon", "movie")
		if r.Code == 0 || !strings.Contains(r.Err, "above 0 dB needs a plus: vol +5dB (did you mean -5dB?)") || len(sim.State().Calls) != 0 {
			t.Fatalf("%s: %d %q, calls %v", line, r.Code, r.Err, sim.State().Calls)
		}
	}
	h.File("config/beam/scenes/movie", "-s avr vol +5dB\n", 0o600)
	if r := h.Run("rimokon", "movie"); r.Code != 0 || sim.State().Volume != 170 {
		t.Fatalf("explicit plus in scene: %d %q, volume %d", r.Code, r.Err, sim.State().Volume)
	}
}
