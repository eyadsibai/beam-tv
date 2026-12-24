//go:build linux || darwin

package samsung

// Status, power, sound, keys, inputs, the remote, and what a Samsung TV can't do.

import (
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestStatus_Status(t *testing.T) { newTV(t).Beam("status").Want(0, on, "") }

func TestStatus_Standby(t *testing.T) {
	// beam tv status exits 1 in standby, before the volume; beam status still exits 0
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("status").Want(0, standby, "")
}

func TestStatus_ParamsAreRefusedBeforeAnythingAsksTheTV(t *testing.T) {
	// samsungtv took --params and its JSON as part of the app's name
	h := newTV(t)
	h.Beam("app", "netflix", "--params", `{"a": 1}`).Want(2, "", cant("open an app with --params"))
	h.wantUntouched()
}

func TestStatus_TheTVOff(t *testing.T) {
	h := newTV(t)
	h.tv(nowhere)
	h.Beam("status").Want(0, "", notReachable(nowhere))
}

func TestStatus_ATVThatNeverAnswers(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"silent": []string{"rest"}})
	h.Beam("status").Want(0, "", notReachable(h.host))
}

func TestStatus_AReplyThatIsntJSONIsNotReachable(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"garbled": "text"})
	h.Beam("status").Want(0, "", notReachable(h.host))
}

func TestStatus_AReplyWithNoDeviceIsOn(t *testing.T) {
	// No device description, so no name ("?") and no PowerState ("on")
	h := newTV(t)
	h.sim.Set(to{"garbled": "no_device"})
	h.Beam("status").Want(0, "tv:      ? \npower:   on\nvolume: 15\n", "")
}

func TestStatus_ItSavesTheMAC(t *testing.T) {
	h := newTV(t)
	h.noMAC()
	h.Beam("status").Want(0, on, "")
	h.wantFile(config, "default = 'living'\n[tv.living]\nkind = 'samsung'\nhost = '"+h.host+"'\nmac = '"+mac+"'\n")
}

func TestStatus_ButNotForATVGivenBySamsungtvHost(t *testing.T) {
	h := newTV(t)
	h.noMAC()
	before := h.read(config)
	h.with("SAMSUNGTV_HOST="+h.host).Beam("status").Want(0, on, "")
	h.wantFile(config, before)
}

func TestStatus_StatusNeverAsksToPair(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"forget": true})
	h.Beam("status").Want(0, on, "")
	h.wantPrompts(0)
}

// statusJSON is beam status --json for the TV at host, on, with each old text (there once) as new.
func (h *home) statusJSON(host string, oldnew ...string) string {
	h.t.Helper()
	s := contract.StatusGolden(h.t, "status.json")
	for i, pairs := 0, append(oldnew, "HOST", host); i < len(pairs); i += 2 {
		if !strings.Contains(s, pairs[i]) {
			h.t.Fatalf("status.json has no %q", pairs[i])
		}
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	return s
}

func TestStatus_JSON(t *testing.T) {
	h := newTV(t)
	h.Beam("status", "--json").Want(0, h.statusJSON(h.host), "")
}

func TestStatus_JSONInStandby(t *testing.T) {
	// The name and power, but not reachable (beam tv status exits 1), so not on
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("status", "--json").Want(0, h.statusJSON(h.host, `"reachable": true`, `"reachable": false`, `"power": "on"`, `"power": "standby"`,
		`"on": true`, `"on": false`, `"volume": 15`, `"volume": null`), "")
}

func TestStatus_JSONWithTheTVOff(t *testing.T) {
	h := newTV(t)
	h.tv(nowhere)
	h.Beam("status", "--json").Want(0, h.statusJSON(nowhere, `"reachable": true`, `"reachable": false`, `"power": "on"`, `"power": ""`,
		`"on": true`, `"on": false`, `"volume": 15`, `"volume": null`, `"name": "`+tv+`"`, `"name": ""`), "")
}

func TestPower_Off(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"off"}, {"tv", "off"}} {
		t.Run(name(args), func(t *testing.T) {
			h := newTV(t)
			h.Beam(args...).Want(0, "", "")
			h.wantKeys("KEY_POWER")
			h.Until("the TV to go to standby", func() bool { return h.state().Power == "standby" })
		})
	}
}

func TestPower_OffWhenItsInStandbySendsNoToggle(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("off").Want(0, "already off\n", "")
	h.wantKeys()
}

func TestPower_OffWhenItDoesntAnswer(t *testing.T) {
	h := newTV(t)
	h.tv(nowhere)
	h.Beam("off").Want(0, "already off\n", "")
}

func TestPower_OffWhenTheReplyIsntJSON(t *testing.T) {
	// A reply that isn't JSON counts as no answer
	h := newTV(t)
	h.sim.Set(to{"garbled": "text"})
	h.Beam("off").Want(0, "already off\n", "")
	h.wantKeys()
}

func TestPower_OffWhenTheReplyIsntADeviceDescription(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"garbled": "no_device"})
	h.Beam("off").Want(1, "", "samsungtv: the TV at "+h.host+" sent an answer that isn't a device description, so the power key wasn't sent\n")
	h.wantKeys()
}

func TestPower_OnWhenItsOn(t *testing.T) {
	h := newTV(t)
	h.Beam("on").Want(0, "already on\n", "")
	h.Beam("tv", "on").Want(0, "already on\n", "")
	h.noMAC() // the MAC isn't needed then
	h.Beam("on").Want(0, "already on\n", "")
}

func TestPower_OnSendsTheWakePacket(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.with(noWOL).Beam("on").Want(0, woken, "")
	h.with(noWOL).Beam("tv", "on").Want(0, woken, "")
	h.tv(nowhere) // off altogether
	h.with(noWOL).Beam("on").Want(0, woken, "")
}

func TestPower_OnWithoutASavedMAC(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.noMAC()
	h.with(noWOL).Beam("on").Want(1, "", "samsungtv: no MAC address saved yet; run rimokon status once while the TV is on\n")
}

func TestPower_OnForATVGivenBySamsungtvHost(t *testing.T) {
	h := newTV(t)
	h.with(noWOL, "SAMSUNGTV_HOST="+nowhere).Beam("on").Want(1, "", "samsungtv: the TV at "+nowhere+" isn't on, and Wake-on-LAN needs "+
		"its MAC address, which is only saved for the configured TV (SAMSUNGTV_HOST points elsewhere)\n")
}

func TestPower_OnHeldBackByNoDiscovery(t *testing.T) {
	// ::1 has no /24 of its own to broadcast to, so only 255.255.255.255 is left, which
	// BEAM_NO_DISCOVERY drops. What's tested is that nothing is sent, so there's no
	// BEAM_TEST_NO_WOL: in a run without a network of its own, only BEAM_NO_DISCOVERY (which
	// every run has) keeps a packet for a made-up MAC from going out
	h := newTV(t)
	h.tv("::1")
	h.Beam("on").Want(1, "", "samsungtv: not waking the TV: BEAM_NO_DISCOVERY is set, and the wake packet would leave this machine\n")
}

func TestSound_Volume(t *testing.T) {
	h := newTV(t)
	h.Beam("vol").Want(0, "15\n", "")
	h.Beam("volume").Want(0, "15\n", "")
}

func TestSound_SetVolume(t *testing.T) {
	h := newTV(t)
	h.Beam("vol", "30").Want(0, "", "")
	if v := h.state().Volume; v != 30 {
		t.Errorf("the volume is %d, want 30", v)
	}
	h.wantKeys() // over DLNA, not keys
}

func TestSound_StepsAreKeys(t *testing.T) {
	h := newTV(t)
	for arg, key := range map[string]string{"up": "KEY_VOLUP", "+": "KEY_VOLUP", "down": "KEY_VOLDOWN", "-": "KEY_VOLDOWN"} {
		h.sim.Set(to{"clear": true})
		h.Beam("vol", arg).Want(0, "", "")
		h.wantKeys(key)
	}
}

func TestSound_ABadLevel(t *testing.T) {
	h := newTV(t)
	h.Beam("vol", "loud").Want(1, "", "samsungtv: usage: rimokon tv vol [N|up|down]\n")
	h.Beam("vol", "-5").Want(1, "", "samsungtv: usage: rimokon tv vol [N|up|down]\n")
}

func TestSound_MuteAndUnmute(t *testing.T) {
	h := newTV(t)
	h.Beam("mute").Want(0, "", "")
	if !h.state().Muted {
		t.Error("the TV isn't muted")
	}
	h.Beam("unmute").Want(0, "", "")
	if h.state().Muted {
		t.Error("the TV is still muted")
	}
	h.wantKeys() // over DLNA, not KEY_MUTE (a toggle)
}

func TestSound_InStandbyDLNASaysSo(t *testing.T) {
	t.Parallel()
	// dlna's own message and exit code come through
	for _, args := range [][]string{{"vol"}, {"vol", "20"}, {"mute"}, {"unmute"}} {
		t.Run(name(args), func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(to{"power": "standby"})
			h.Beam(args...).Want(1, "", "dlna: "+h.host+" didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\n"+
				"probably dropping the reply. Fix it once with:  rimokon firewall\n")
		})
	}
}

func TestKeys_SharedNamesBecomeSamsungs(t *testing.T) {
	h := newTV(t)
	h.Beam("key", "back", "ok", "select", "volumeup", "volumedown", "channelup", "channeldown", "input", "fastforward", "rew",
		"blue", "up", "home").Want(0, "", "")
	h.wantKeys("KEY_RETURN", "KEY_ENTER", "KEY_ENTER", "KEY_VOLUP", "KEY_VOLDOWN", "KEY_CHUP", "KEY_CHDOWN", "KEY_SOURCE",
		"KEY_FF", "KEY_REWIND", "KEY_CYAN", "KEY_UP", "KEY_HOME")
}

func TestKeys_Info(t *testing.T) {
	// KEY_INFO, which Samsung lists (Info, 457): what it does on a Tizen TV is unverified (#305)
	h := newTV(t)
	h.Beam("key", "info").Want(0, "", "")
	h.wantKeys("KEY_INFO")
}

func TestKeys_RawCodesPassThrough(t *testing.T) {
	h := newTV(t)
	h.Beam("key", "KEY_MENU", "key_tools").Want(0, "", "")
	h.wantKeys("KEY_MENU", "KEY_TOOLS")
}

func TestKeys_AGapBetweenKeys(t *testing.T) {
	// The whole command needs two 200ms waits. The driver's sender-side
	// tests assert each wait independently: queued frames can be read
	// back-to-back when the simulated TV's reader was delayed (#524).
	h := newTV(t)
	began := time.Now()
	h.Beam("key", "up", "down", "left").Want(0, "", "")
	if elapsed := time.Since(began); elapsed < 400*time.Millisecond {
		t.Errorf("three keys took %v, want at least 400ms", elapsed)
	}
	h.Until("all three keys to arrive", func() bool { return len(h.state().Keys) >= 3 })
	h.wantKeys("KEY_UP", "KEY_DOWN", "KEY_LEFT")
	if got := h.state().Clients; len(got) != 1 || got[0] != "Beam" {
		t.Errorf("keys used connections %q, want one", got)
	}
}

func TestKeys_NoKeys(t *testing.T) {
	newTV(t).Beam("key").Want(1, "", "samsungtv: usage: rimokon tv key UP|DOWN|ENTER|RETURN|HOME|... (several allowed)\n")
}

func TestKeys_TheTVOff(t *testing.T) {
	h := newTV(t)
	h.tv(nowhere)
	h.Beam("key", "up").WantMatch(1, "", didntTake(nowhere, ".+"))
}

func TestKeys_InStandby(t *testing.T) {
	// The WebSocket isn't served in standby: the handshake's 503 is the reason
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("key", "up").WantMatch(1, "", didntTake(h.host, "Handshake status 503 Service Unavailable.*"))
}

func TestKeys_ATVThatNeverAnswers(t *testing.T) {
	// Ten seconds for the connect message
	h := newTV(t)
	h.sim.Set(to{"silent": []string{"ws"}})
	h.Beam("key", "up").WantMatch(1, "", didntTake(h.host, "Connection timed out"))
}

func TestKeys_MediaKeys(t *testing.T) {
	h := newTV(t)
	for cmd, key := range map[string]string{"play": "KEY_PLAY", "pause": "KEY_PAUSE", "stop": "KEY_STOP", "ff": "KEY_FF", "rew": "KEY_REWIND"} {
		for _, args := range [][]string{{cmd}, {"tv", cmd}} {
			h.sim.Set(to{"clear": true})
			h.Beam(args...).Want(0, "", "")
			h.wantKeys(key)
		}
	}
}

func TestKeys_AMediaKeyWithTheTVOff(t *testing.T) {
	h := newTV(t)
	h.tv(nowhere)
	h.Beam("pause").WantMatch(1, "", didntTake(nowhere, ".+"))
}

func TestInputs_NoArgumentOpensTheSourceMenu(t *testing.T) {
	h := newTV(t)
	h.Beam("input").Want(0, "", "")
	h.wantKeys("KEY_SOURCE")
}

func TestInputs_HDMIN(t *testing.T) {
	h := newTV(t)
	h.Beam("input", "3").Want(0, "", "")
	h.wantKeys("KEY_HDMI3")
	if s := h.state().Source; s != "HDMI3" {
		t.Errorf("the TV shows %s", s)
	}
}

func TestInputs_ABadInput(t *testing.T) {
	newTV(t).Beam("input", "hdmi2").Want(1, "", "samsungtv: usage: rimokon tv input [N]   (N = HDMI number)\n")
}

func TestUnsupported_WhatSamsungCant(t *testing.T) {
	// samsungtv said it in two ways, exit 1; beam says it as for every TV, whatever the
	// command was given, and asks the TV nothing
	h := newTV(t)
	for _, c := range []struct {
		what string
		args []string
	}{
		{"show a message", []string{"notify", "hi"}}, {"show a message", []string{"notify"}}, {"run a pipe", []string{"pipe"}},
		{"close an app", []string{"close", "netflix"}}, {"close an app", []string{"close"}}, {"type", []string{"type", "hello"}},
		{"type", []string{"type"}}, {"type on an app's letter grid", []string{"gridtype", "hello"}},
		{"take a screenshot", []string{"shot"}}, {"take a screenshot", []string{"shot", "x.txt"}}, {"take a screenshot", []string{"peek"}},
		{"turn its screen off or on", []string{"tv", "screen", "off"}}, {"turn its screen off or on", []string{"tv", "screen"}},
	} {
		h.Beam(c.args...).Want(2, "", cant(c.what))
		if c.args[0] != "tv" {
			h.Beam(append([]string{"tv"}, c.args...)...).Want(2, "", cant(c.what))
		}
	}
	h.wantUntouched()
}

func TestUnsupported_PipeWithASpeaker(t *testing.T) {
	// The same with a speaker linked: it isn't handed back to the bash beam for that
	h := newTV(t)
	h.speaker()
	h.Beam("pipe").Want(2, "", cant("run a pipe"))
	h.wantUntouched()
}

func TestUnsupported_WhatOnlyLGHas(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"foreground"}, {"ytsearch", "cats"}, {"devmode"}, {"frob"}, {"tv", "on"}} {
		h.Beam(append([]string{"tv"}, args...)...).Want(1, "", "samsungtv: unknown command '"+args[0]+"'; see: rimokon tv --help\n")
	}
}

const remoteHelp = "remote: arrows move · Enter OK · Backspace back · h home · s source · i info\r\n" +
	"        + / - volume · m mute · space pause · p play · q quit\r\n"

// types types a key, once, and waits for the TV to have had n keys in all.
func (h *home) types(tm *contract.Terminal, key string, n int) {
	h.t.Helper()
	tm.Type(key)
	h.Until("the TV to have the key", func() bool { return len(h.state().Keys) >= n })
}

func TestRemote_NeedsATerminal(t *testing.T) {
	newTV(t).Beam("remote").Want(1, "", "samsungtv: remote needs a terminal\n")
}

func TestRemote_KeysFromTheTerminal(t *testing.T) {
	h := newTV(t)
	tm := h.Terminal("remote")
	tm.WaitFor("q quit\r\n")
	tm.WaitRaw()
	for i, key := range []string{"\x1b[A", "h", "+"} {
		h.types(tm, key, i+1)
	}
	tm.Type("q")
	tm.WantEnd(0)
	h.wantKeys("KEY_UP", "KEY_HOME", "KEY_VOLUP")
	if !strings.HasPrefix(tm.Screen(), remoteHelp) {
		t.Errorf("the terminal shows %q", tm.Screen())
	}
}

func TestRemote_TheTerminalGoesAway(t *testing.T) {
	// Its window closed: beam remote ends, exit 0, with nothing on stderr
	h := newTV(t)
	tm := h.KeysTerminal("remote")
	tm.WaitRaw()
	h.types(tm, "h", 1)
	tm.HangUp()
	tm.Wait().WantMatch(0, anything, "")
	h.wantKeys("KEY_HOME")
}

func TestRemote_ATerminalNobodyReads(t *testing.T) {
	// Neither raw mode nor the end of the remote waits for its output to be read: on macOS a
	// terminal's settings changed with TCSADRAIN do (Linux never waits)
	h := newTV(t)
	tm := h.UnreadTerminal("remote")
	tm.WaitRaw()
	h.types(tm, "h", 1)
	tm.Type("q")
	tm.WantEnd(0)
	h.wantKeys("KEY_HOME")
}

// twoTVs is newTV with another, bedroom, that's off.
func twoTVs(t *testing.T) *home {
	h := newTV(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nmac = '" + (mac) + "'\nkind = 'samsung'\nhost = '" + (h.host) + "'\n[tv.bedroom]\nkind = 'samsung'\nhost = '" + (nowhere) + "'\n")
	return h
}

func TestWhichTV_TheCurrentTV(t *testing.T) { twoTVs(t).Beam("vol").Want(0, "15\n", "") }

func TestWhichTV_TheTVNamedFirst(t *testing.T) {
	h := twoTVs(t)
	for _, args := range [][]string{{"living", "vol"}, {"liv", "vol"}, {"-t", "living", "vol"}, {"--tv=living", "vol"}} {
		h.Beam(args...).Want(0, "15\n", "")
	}
	h.Beam("bedroom", "status").Want(0, "", notReachable(nowhere))
	h.Beam("-t", "bed", "off").Want(0, "already off\n", "")
}
