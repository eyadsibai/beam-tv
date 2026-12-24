//go:build linux || darwin

package lg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLGPairing_OpenWithSavedKey(t *testing.T) {
	h := newTV(t)
	before := h.state().Prompts
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "")
	h.baseWantPrompts(before)
}

func TestLGPairing_PairAgain(t *testing.T) {
	h := newTV(t)
	before := h.state().Prompts
	h.Beam("tv", "pair").Want(0, "paired.\n", prompt)
	h.baseWantPrompts(before + 1)
	h.baseWantPrivateKey(key)
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "")
}

func TestLGPairing_ForgottenKey(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"forget": true})
	before := h.state().Prompts
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", prompt)
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "")
	h.baseWantPrompts(before + 1)
	h.baseWantPrivateKey(key)
}

func TestLGPairing_Refused(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"forget": true, "pairing": "deny"})
	const refused = "lgtv: pairing refused: 403 User denied access\n"
	h.Beam("tv", "vol").Want(1, "", prompt+refused)
	h.Beam("tv", "pair").Want(1, "", prompt+refused+"The TV refused this computer.\nTry: run it again and choose Yes on the TV.\n")
}

func TestLGPairing_OverrideHasItsOwnKey(t *testing.T) {
	h := newTV(t)
	h.tvs("living", tvSettings("living", "lg", nowhere))
	before := h.read(config)
	prompts := h.state().Prompts
	override := h.with("LGTV_HOST=" + h.host)
	override.Beam("tv", "vol").Want(0, "volume:  12 \n", prompt)
	override.Beam("tv", "host").Want(0, h.host+"\n", "")
	h.baseWantPrompts(prompts + 1)
	h.baseWantPrivateKey(filepath.Join(filepath.Dir(key), "override-"+h.host+".lg-client-key"))
	if got := h.read(config); got != before {
		t.Errorf("override changed the configured TV: got %q, want %q", got, before)
	}
	override.Beam("tv", "vol").Want(0, "volume:  12 \n", "")
}

func TestLGPairing_StalledHandshake(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"stall_handshakes": 1})
	args := []string{"tv", "vol"}
	p := h.start(args...)
	// The retry deadline starts once the simulator has accepted and stalled the handshake.
	h.Until("the first stalled handshake", func() bool { return p.Ended() || h.state().Stalled > 0 })
	h.Within(5*time.Second, "beam to finish after the stalled handshake", p.Ended)
	p.Wait().Want(0, "volume:  12 \n", "")
	if got := h.state().Stalled; got != 1 {
		t.Errorf("handshakes stalled %d, want one", got)
	}
}

func (h *home) baseWantPrompts(want int) {
	h.t.Helper()
	if got := h.state().Prompts; got != want {
		h.t.Errorf("pairing prompts %d, want %d", got, want)
	}
}

func (h *home) baseWantPrivateKey(path string) {
	h.t.Helper()
	info, err := os.Stat(h.Path(path))
	must(h.t, err)
	if info.Mode().Perm() != 0o600 {
		h.t.Errorf("%s permissions %o, want 0600", path, info.Mode().Perm())
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}\n?$`).MatchString(h.read(path)) {
		h.t.Errorf("%s does not contain a 32-digit client key", path)
	}
}

func TestLGTVStatus_Power(t *testing.T) {
	h := newTV(t)
	for _, power := range []string{"Active", "Screen Off", "Active Standby"} {
		h.sim.Set(to{"power": power})
		app := liveTV
		if power == "Active Standby" {
			app = "?" // no app on screen in standby, as a real LG (#628)
		}
		h.Beam("tv", "status").Want(0, "power:   "+power+"\napp:     "+app+"\nvolume:  12 \n", "")
	}
	h.sim.Set(to{"power": "Active", "errors": to{"ssap://com.webos.service.tvpower/power/getPowerState": "401 insufficient permissions"}})
	h.Beam("tv", "status").Want(0, "app:     "+liveTV+"\nvolume:  12 \n", "")
}

func TestLGTVPower_Screen(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "screen", "off").Want(0, "", "")
	h.wantPower("Screen Off")
	h.Beam("tv", "status").Want(0, "power:   Screen Off\napp:     "+liveTV+"\nvolume:  12 \n", "")
	h.Beam("tv", "screen", "on").Want(0, "", "")
	h.wantPower("Active")
	for _, args := range [][]string{{"tv", "screen"}, {"tv", "screen", "dim"}} {
		h.Beam(args...).Want(1, "", "lgtv: usage: rimokon tv screen off|on\n")
	}
}

func TestLGTVPower_CommandsWhileOff(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "off"})
	for _, args := range [][]string{{"status"}, {"vol"}, {"off"}, {"apps"}, {"key", "up"}, {"pipe"}} {
		out := ""
		if args[0] == "pipe" {
			out = "{\"power\": \"off\"}\n"
		}
		h.Beam(append([]string{"tv"}, args...)...).WantMatch(1, out, unreachable(h.host))
	}
}

func TestLGTVPower_PipeSaysAtOnceTheTVIsOff(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "off"})
	p := h.Start("tv", "pipe")
	const first = "{\"power\": \"off\"}\n"
	h.Within(5*time.Second, "the pipe to report that the TV is off", func() bool {
		return strings.HasPrefix(p.Out(), first) || p.Ended()
	})
	p.CloseInput()
	p.Wait().WantMatch(1, first, unreachable(h.host))
}

func TestLGTVPower_PipeDoesNotReportOffWhenTheTVAnswers(t *testing.T) {
	h := newTV(t)
	p := h.Start("tv", "pipe")
	h.Until("the first pipe update", func() bool {
		return strings.Contains(p.Out(), "\n") || p.Ended()
	})
	line, _, _ := strings.Cut(p.Out(), "\n")
	var update struct {
		Power string `json:"power"`
	}
	if err := json.Unmarshal([]byte(line), &update); err != nil || update.Power == "off" {
		t.Fatalf("first update for the TV that's on: %q, stderr %q", line, p.Err())
	}
	p.CloseInput()
	if r := p.Wait(); r.Code != 0 || r.Err != "" {
		t.Errorf("pipe exit %d, stderr %q", r.Code, r.Err)
	}
}

func TestLGTVPower_WontUseConfiguredMACForOverride(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.with("LGTV_HOST="+nowhere).Beam("tv", "on").Want(1, "", "lgtv: Wake-on-LAN needs the MAC address of the TV at "+nowhere+
		", which is only saved for the configured TV (LGTV_HOST points elsewhere)\n")
}

func TestLGTVSound_LevelsAndSteps(t *testing.T) {
	h := newTV(t)
	for _, cmd := range []string{"vol", "volume"} {
		h.Beam("tv", cmd).Want(0, "volume:  12 \n", "")
	}
	for _, c := range []struct {
		arg  string
		want int
	}{{"up", 13}, {"+", 14}, {"down", 13}, {"-", 12}, {"30", 30}, {"150", 100}, {"0", 0}} {
		h.Beam("tv", "vol", c.arg).Want(0, "", "")
		h.wantVolume(c.want, false)
		if c.arg == "30" {
			h.Beam("tv", "vol").Want(0, "volume:  30 \n", "")
		}
	}
	// The seal interprets 1.5 as a numeric IP address outside loopback.
	for _, bad := range []string{"loud", "-5", "127.5"} {
		h.Beam("tv", "vol", bad).Want(1, "", "lgtv: usage: rimokon tv vol [N|up|down]\n")
	}
}

func TestLGTVSound_MuteAndSoundbar(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "mute").Want(0, "", "")
	h.wantMuted(true)
	h.Beam("tv", "vol").Want(0, "volume:  12 (muted)\n", "")
	h.Beam("tv", "status").Want(0, muted, "")
	h.Beam("tv", "unmute").Want(0, "", "")
	h.wantMuted(false)
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "")
	h.sim.Set(to{"sound_output": "external_arc"})
	h.Beam("tv", "vol", "25").Want(0, "", "")
	h.Beam("tv", "vol").Want(0, "volume:  25 \n", "")
}

func TestLGTVSound_MediaKeys(t *testing.T) {
	h := newTV(t)
	for _, cmd := range []string{"play", "pause", "stop", "ff", "rew"} {
		h.Beam("tv", cmd).Want(0, "", "")
	}
	want := []string{"play", "pause", "stop", "fastForward", "rewind"}
	if got := h.state().Media; !slices.Equal(got, want) {
		t.Errorf("media commands %v, want %v", got, want)
	}
}

func TestLGTVInputs_Connected(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "input").Want(0, "HDMI_1       Game Console\nHDMI_2       PC\n"+
		"HDMI_3       HDMI 3   (nothing connected)\nHDMI_4       HDMI 4   (nothing connected)\n", "")
	h.sim.Set(to{"inputs": to{
		"HDMI_1": to{"connected": false, "hdmiPlugIn": false},
		"HDMI_3": to{"connected": true, "hdmiPlugIn": false},
	}})
	h.Beam("tv", "hdmi").Want(0, "HDMI_1       Game Console   (nothing connected)\nHDMI_2       PC\n"+
		"HDMI_3       HDMI 3\nHDMI_4       HDMI 4   (nothing connected)\n", "")
}

func TestLGTVInputs_SwitchAndUnknown(t *testing.T) {
	h := newTV(t)
	for _, arg := range []string{"9", "dvd"} {
		h.Beam("tv", "input", arg).Want(1, "", "lgtv: no input matching '"+arg+"'; see: rimokon tv input\n")
		h.baseWantApp(liveTV)
	}
	for _, c := range []struct{ arg, input, label string }{
		{"2", "2", "PC"}, {"hdmi_1", "1", "Game Console"}, {"game", "1", "Game Console"},
		{"pc", "2", "PC"}, {"4", "4", "HDMI 4"},
	} {
		h.Beam("tv", "input", c.arg).Want(0, "switched to HDMI_"+c.input+" ("+c.label+")\n", "")
		h.baseWantApp("com.webos.app.hdmi" + c.input)
	}
}

func TestLGTVErrors_RequestRefused(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"errors": to{"ssap://audio/getVolume": "401 insufficient permissions"}})
	h.Beam("tv", "vol").Want(1, "", "lgtv: vol failed: 401 insufficient permissions\n")
	h.sim.Set(to{"errors": to{"ssap://com.webos.applicationManager/listLaunchPoints": "401 insufficient permissions"}})
	h.Beam("tv", "apps").Want(1, "", "lgtv: apps failed: 401 insufficient permissions\n")
}

func TestLGTVErrors_RequestUnanswered(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"unanswered": []string{"ssap://audio/getVolume"}})
	p := h.start("tv", "vol")
	h.Within(30*time.Second, "the unanswered volume command to end", p.Ended)
	p.Wait().Want(1, "", "lgtv: vol failed: the TV didn't answer\n")
}

func TestLGTVErrors_NoTVSetUp(t *testing.T) {
	for _, cmd := range []string{"vol", "host"} {
		t.Run(cmd, func(t *testing.T) {
			h := newTV(t)
			h.tvs("")
			h.Home.Beam("tv", cmd).Want(1, "", "beam: no TV is set up yet; run: rimokon setup\n")
		})
	}
}
