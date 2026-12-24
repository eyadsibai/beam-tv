//go:build linux

package cec

// The commands that do one thing and end.

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestStatus_On(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"status"}, {"tv", "status"}} {
		t.Run(name(args), func(t *testing.T) {
			h := newTV(t, "auto")
			h.Beam(args...).Want(0, on, "")
			h.wantSession("pow 0", "name 0", "gas")
		})
	}
}

func TestStatus_StandbyAndTurning(t *testing.T) {
	t.Parallel()
	// beam tv status exits 1 when the TV isn't on (wait-tv relies on it); beam status still exits 0
	for power, said := range map[string]string{"standby": "standby", "to-on": "turning on", "to-standby": "turning off"} {
		t.Run(power, func(t *testing.T) {
			h := newTV(t, "auto")
			out := "tv:      TV (HDMI-CEC, auto)\npower:   " + said + "\n"
			h.With("CEC_STUB_POWER="+power).Beam("status").Want(0, out, "")
			h.wantSession("pow 0", "name 0", "gas")
			h.With("CEC_STUB_POWER="+power).Beam("tv", "status").Want(1, out, "")
		})
	}
}

func TestStatus_ATVThatDoesntAnswer(t *testing.T) {
	h := newTV(t, "auto")
	silent := h.With("CEC_STUB_POWER=unknown")
	silent.Beam("status").Want(0, "", noAnswer)
	h.wantSession("pow 0") // nothing more is asked
	silent.Beam("tv", "status").Want(1, "", noAnswer)
}

func TestStatus_AnAudioSystem(t *testing.T) {
	h := newTV(t, "auto")
	h.With(audio20).Beam("status").Want(0, on+"volume:  20\n", "")
	h.With(audio20Muted).Beam("status").Want(0, on+"volume:  20 (muted)\n", "")
	h.With("CEC_STUB_AUDIO=1e").Beam("status").Want(0, on+"volume:  30\n", "")
}

func TestStatus_AnOlderLibcecWithoutGas(t *testing.T) {
	// gas prints nothing before libcec 7.1.1: no level to report, even with an audio system
	h := newTV(t, "auto")
	h.With(oldLibcec, audio20).Beam("status").Want(0, on, "")
	h.wantSent(withSelf("pow 0", "name 0", "gas")...)
}

func TestStatus_ABusyBus(t *testing.T) {
	// libcec's log lines between the answers change nothing
	h := newTV(t, "auto")
	h.With("CEC_STUB_BUSY_LINES=4", "CEC_STUB_AUDIO=1e").Beam("status").Want(0, on+"volume:  30\n", "")
}

// statusJSON is beam status --json for a TV that's on, with each old text (there once) as new.
func statusJSON(t *testing.T, oldnew ...string) string {
	t.Helper()
	s := contract.StatusGolden(t, "status.json")
	for i := 0; i < len(oldnew); i += 2 {
		if !strings.Contains(s, oldnew[i]) {
			t.Fatalf("status.json has no %q", oldnew[i])
		}
		s = strings.Replace(s, oldnew[i], oldnew[i+1], 1)
	}
	return s
}

func TestStatus_JSON(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("status", "--json").Want(0, statusJSON(t), "")
	h.wantSent(withSelf("pow 0", "name 0", "gas")...)
}

func TestStatus_JSONWithAnAudioSystem(t *testing.T) {
	h := newTV(t, "auto")
	h.With(audio20Muted).Beam("status", "--json").Want(0,
		statusJSON(t, `"volume": null`, `"volume": 20`, `"muted": false`, `"muted": true`), "")
}

func TestStatus_JSONInStandby(t *testing.T) {
	// The name and power, but not reachable (beam tv status exits 1), so not on
	h := newTV(t, "auto")
	h.With("CEC_STUB_POWER=standby").Beam("status", "--json").Want(0,
		statusJSON(t, `"reachable": true`, `"reachable": false`, `"power": "on"`, `"power": "standby"`, `"on": true`, `"on": false`), "")
}

func TestStatus_JSONWhenTheTVDoesntAnswer(t *testing.T) {
	h := newTV(t, "auto")
	h.With("CEC_STUB_POWER=unknown").Beam("status", "--json").Want(0,
		statusJSON(t, `"reachable": true`, `"reachable": false`, `"power": "on"`, `"power": ""`,
			`"name": "TV (HDMI-CEC, auto)"`, `"name": ""`, `"on": true`, `"on": false`), "")
}

func TestPower_OnAndOffAreSingleCommands(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args      []string
		out, sent string
	}{
		{[]string{"on"}, turnedOn, "on 0"},
		{[]string{"tv", "on"}, turnedOn, "on 0"},
		{[]string{"off"}, turnedOff, "standby 0"},
		{[]string{"tv", "off"}, turnedOff, "standby 0"},
	} {
		t.Run(name(c.args), func(t *testing.T) {
			h := newTV(t, "auto")
			h.Beam(c.args...).Want(0, c.out, "")
			h.wantSingle(c.sent)
		})
	}
}

func TestPower_OnAndOffOnABusyBus(t *testing.T) {
	h := newTV(t, "auto")
	h.With("CEC_STUB_BUSY_LINES=3").Beam("on").Want(0, turnedOn, "")
	h.wantSingle("on 0")
}

func TestInput_InputMakesThisComputerTheActiveSource(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"input"}, {"tv", "input"}, {"tv", "hdmi"}} {
		t.Run(name(args), func(t *testing.T) {
			h := newTV(t, "auto")
			h.Beam(args...).Want(0, "the TV is showing this computer\n", "")
			h.wantSingle("as")
		})
	}
}

func TestInput_InputTakesNoArgument(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("input", "2").Want(1, "", "cectv: over HDMI-CEC, input switches the TV to this computer: rimokon input\n")
	h.wantUntouched()
}

func TestVolume_TheLevel(t *testing.T) {
	h := newTV(t, "auto")
	h.With(audio20).Beam("vol").Want(0, "20\n", "")
	h.wantSession("gas")
}

func TestVolume_NoLevelWithoutAnAudioSystem(t *testing.T) {
	t.Parallel()
	for what, env := range map[string][]string{"no audio system": nil, "an older libcec": {oldLibcec, audio20}} {
		for _, args := range [][]string{{"vol"}, {"vol", "30"}} {
			t.Run(what+" "+name(args), func(t *testing.T) {
				h := newTV(t, "auto")
				h.With(env...).Beam(args...).Want(1, "", noLevel)
				h.wantSession("gas")
			})
		}
	}
}

func TestVolume_NStepsUpAndDown(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		what  string
		args  []string
		env   []string
		out   string
		step  string
		times int
	}{
		{"up", []string{"vol", "30"}, []string{audio20}, "30\n", "volup", 5}, // the stand-in steps by 2
		{"down, stopping once past it", []string{"vol", "15"}, []string{audio20}, "14\n", "voldown", 3},
		{"there already", []string{"vol", "20"}, []string{audio20}, "20\n", "", 0},
		{"250 is 100", []string{"volume", "250"}, []string{"CEC_STUB_AUDIO=62", "CEC_STUB_VOL_STEP=1"}, "100\n", "volup", 2},
	} {
		t.Run(c.what, func(t *testing.T) {
			h := newTV(t, "auto")
			h.With(c.env...).Beam(c.args...).Want(0, c.out, "")
			h.wantSession(steps(c.step, c.times)...)
		})
	}
}

// steps is the level asked, then step n times.
func steps(step string, n int) []string {
	lines := []string{"gas"}
	for range n {
		lines = append(lines, step)
	}
	return lines
}

func TestVolume_Stuck(t *testing.T) {
	// Three presses without a change, and it gives up where it is
	h := newTV(t, "auto")
	h.With(audio20, "CEC_STUB_VOL_STEP=0").Beam("vol", "30").Want(0, "20\n", "")
	h.wantSession(steps("volup", 3)...)
}

func TestVolume_AtMost60Steps(t *testing.T) {
	h := newTV(t, "auto")
	h.With("CEC_STUB_AUDIO=00", "CEC_STUB_VOL_STEP=1").Beam("vol", "100").Want(0, "60\n", "")
	h.wantSession(steps("volup", 60)...)
}

// upAndDown are the ways to say vol up and down: what cec-client is sent, and the TV's own key.
var upAndDown = []struct{ arg, sent, code string }{
	{"up", "volup", "41"}, {"+", "volup", "41"}, {"down", "voldown", "42"}, {"-", "voldown", "42"},
}

func TestVolume_UpAndDownGoToTheAudioSystem(t *testing.T) {
	t.Parallel()
	for _, c := range upAndDown {
		t.Run(c.arg, func(t *testing.T) {
			h := newTV(t, "auto")
			h.With(audio20).Beam("vol", c.arg).Want(0, "", "")
			h.wantSession(c.sent)
		})
	}
}

func TestVolume_UpAndDownGoToTheTVWithoutOne(t *testing.T) {
	t.Parallel()
	// libcec answers 7F (no audio system), so the TV gets the key
	for _, c := range upAndDown {
		t.Run(c.arg, func(t *testing.T) {
			h := newTV(t, "auto")
			h.Beam("vol", c.arg).Want(0, "", "")
			h.wantSent(append(withSelf(c.sent), press(c.code)...)...)
			h.wantStopped(1)
		})
	}
}

func TestVolume_ABadLevel(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("vol", "loud").Want(1, "", "cectv: usage: rimokon tv vol [N|up|down]\n")
	h.wantUntouched()
}

func TestMute_WithAnAudioSystemItTogglesOnlyWhenNeeded(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		what, cmd, env string
		sent           []string
	}{
		{"mute", "mute", audio20, []string{"gas", "mute"}},
		{"mute, muted already", "mute", audio20Muted, []string{"gas"}},
		{"unmute", "unmute", audio20Muted, []string{"gas", "mute"}},
		{"unmute, not muted", "unmute", audio20, []string{"gas"}},
	} {
		t.Run(c.what, func(t *testing.T) {
			h := newTV(t, "auto")
			h.With(c.env).Beam(c.cmd).Want(0, "", "")
			h.wantSession(c.sent...)
		})
	}
}

func TestMute_WithoutOneTheTVsMuteAndRestoreKeys(t *testing.T) {
	t.Parallel()
	for cmd, code := range map[string]string{"mute": "65", "unmute": "66"} {
		t.Run(cmd, func(t *testing.T) {
			h := newTV(t, "auto")
			h.Beam(cmd).Want(0, "", "")
			h.wantSent(append(withSelf("gas"), press(code)...)...)
			h.wantStopped(1)
		})
	}
}

func noKey(key string) string {
	return "cectv: no HDMI-CEC key '" + key + "' (keys: BACK, BLUE, CHANNELDOWN, CHANNELUP, CONTENTS, DOWN, ENTER, " +
		"EXIT, FASTFORWARD, FF, GREEN, GUIDE, HOME, INFO, INPUT, LEFT, MENU, MUTE, MUTEOFF, MUTEON, NEXT, OK, " +
		"PAGEDOWN, PAGEUP, PAUSE, PLAY, PLAYPAUSE, POWER, PREV, PREVIOUS, PREVIOUSCHANNEL, RECORD, RED, RETURN, " +
		"REW, REWIND, RIGHT, ROOTMENU, SELECT, SETTINGS, SOURCE, STOP, UP, VOLUMEDOWN, VOLUMEUP, YELLOW, 0-9)\n"
}

func TestKeys_NamesAndAliases(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("key", "up", "OK", "back").Want(0, "", "")
	h.wantSent(keyed("01", "00", "0D")...)
	h.wantStopped(1)
	h.forget()
	h.Beam("tv", "key", "Channel_Up", "settings", "9").Want(0, "", "")
	h.wantSent(keyed("30", "0A", "29")...)
}

func TestKeys_FromOurOwnAddress(t *testing.T) {
	h := newTV(t, "auto")
	h.With("CEC_STUB_SELF=8").Beam("key", "up").Want(0, "", "")
	h.wantSent("self", "tx 80:44:01", "self", "tx 80:45", "self")
}

func TestKeys_RawCodes(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("key", "0x2b", "home").Want(0, "", "")
	h.wantSent(keyed("2B", "09")...)
}

func TestKeys_ABadNameSendsNothing(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("key", "up", "netflix").Want(1, "", noKey("netflix"))
	h.Beam("key", "0x100").Want(1, "", noKey("0x100"))
	h.wantUntouched()
}

func TestKeys_NoKeys(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("key").Want(1, "", "cectv: usage: rimokon tv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|... (several allowed)\n")
	h.wantUntouched()
}

func TestKeys_VolumeKeysGoToTheAudioSystem(t *testing.T) {
	h := newTV(t, "auto")
	h.With(audio20).Beam("key", "VOLUMEDOWN", "volume_up", "mute").Want(0, "", "")
	h.wantSession("voldown", "volup", "mute")
}

func TestKeys_MediaKeys(t *testing.T) {
	t.Parallel()
	for verb, code := range map[string]string{"play": "44", "pause": "46", "stop": "45", "ff": "49", "rew": "48",
		"next": "4B", "prev": "4C"} {
		for _, args := range [][]string{{verb}, {"tv", verb}} {
			if len(args) == 1 && (verb == "next" || verb == "prev") {
				continue // beam next and prev aren't commands of beam's own
			}
			t.Run(name(args), func(t *testing.T) {
				h := newTV(t, "auto")
				h.Beam(args...).Want(0, "", "")
				h.wantSent(keyed(code)...)
				h.wantStopped(1)
			})
		}
	}
}

func TestAdapters_Auto(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("on").Want(0, turnedOn, "")
	h.wantRuns(single)
	h.Beam("tv", "host").Want(0, "auto\n", "")
}

func TestAdapters_TheTVsAdapterAndAddress(t *testing.T) {
	h := newTV(t, "/dev/cec0")
	h.ConfigTOML("default = 'desk'\n[tv.desk]\nkind = 'cec'\nhost = '/dev/cec0'\naddr = 5\n")
	h.Beam("on").Want(0, turnedOn, "")
	h.wantRuns(onAdapter(single, "/dev/cec0"))
	h.wantSent("on 5")
	h.forget()
	h.Beam("key", "up").Want(0, "", "")
	h.wantRuns(onAdapter(held, "/dev/cec0"))
	h.wantSent("self", "tx 45:44:01", "self", "tx 45:45", "self")
	h.forget()
	h.Beam("status").Want(0, "tv:      TV (HDMI-CEC, /dev/cec0)\npower:   on\n", "")
	h.wantRuns(onAdapter(held, "/dev/cec0"))
	h.wantSent(withSelf("pow 5", "name 5", "gas")...)
	h.wantStopped(1)
	h.Beam("tv", "host").Want(0, "/dev/cec0\n", "")
}

func TestAdapters_AddrInHex(t *testing.T) {
	h := newTV(t, "auto")
	h.ConfigTOML("default = 'desk'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\naddr = 0xe\n")
	h.Beam("on").Want(0, turnedOn, "")
	h.wantSingle("on e")
}

func TestAdapters_ABadAddr(t *testing.T) {
	t.Parallel()
	for _, addr := range []string{"20", "x", "-1"} {
		t.Run(addr, func(t *testing.T) {
			h := newTV(t, "auto")
			// A malformed machine-learned address still reaches driver validation.
			must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
			h.File("state/beam/learned", "BEAM_TV_desk='cec auto addr="+addr+"'\n", 0o600)
			h.Beam("on").Want(1, "", "cectv: addr="+addr+" isn't a CEC logical address (0-14; the TV is 0)\n")
			h.wantUntouched()
		})
	}
}

func TestAdapters_CectvAdapter(t *testing.T) {
	h := newTV(t, "auto")
	other := h.With("CECTV_ADAPTER=/dev/cec1")
	other.Beam("status").Want(0, "tv:      TV (HDMI-CEC, /dev/cec1)\npower:   on\n", "")
	h.wantRuns(onAdapter(held, "/dev/cec1"))
	h.wantSent(withSelf("pow 0", "name 0", "gas")...)
	h.wantStopped(1)
	other.Beam("tv", "host").Want(0, "/dev/cec1\n", "")
}

func TestAdapters_ANameThatIsntAnAdapter(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ env, adapter, name string }{
		{"CECTV_ADAPTER=--bootloader", "auto", "--bootloader"},
		{"CECTV_ADAPTER=", "-x", "-x"},
		{"CECTV_ADAPTER=", "/dev/cec0;reboot", "/dev/cec0;reboot"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newTV(t, c.adapter)
			h.With(c.env).Beam("on").Want(1, "", "cectv: '"+c.name+"' isn't an adapter cec-client knows; see: rimokon adapters\n")
			h.wantUntouched()
		})
	}
}

func TestAdapters_NoAdapter(t *testing.T) {
	// With -s, cec-client says "autodetect FAILED"; held, "...trying autodetect: FAILED"
	h := newTV(t, "auto")
	none := h.With(noAdapters)
	none.Beam("on").Want(1, "", noAdapter)
	h.wantRuns(single)
	none.Beam("status").Want(0, "", noAdapter) // beam status tolerates it
	none.Beam("tv", "status").Want(1, "", noAdapter)
	none.Beam("key", "up").Want(1, "", noAdapter)
	h.wantSent()
}

func TestAdapters_ACecClientThatWontStart(t *testing.T) {
	// Installed but not a program the system runs: said in a line
	h := newTV(t, "auto")
	h.File("bin/cec-client", "not a program", 0o755)
	why := "[Errno 8] Exec format error: '" + h.Path("bin/cec-client") + "'\n"
	h.Beam("key", "up").Want(1, "", "cectv: can't run cec-client: "+why)
	h.Beam("on").Want(1, "", "cectv: "+why)
	h.Beam("tv", "find").Want(1, "", "cectv: "+why)
	h.wantUntouched()
}

func TestAdapters_AnAdapterThatCantBeOpened(t *testing.T) {
	// Autodetect selected a concrete port; the named configuration still says which.
	h := newTV(t, "auto")
	h.With("CEC_STUB_OPEN=fail").Beam("on").Want(1, "", detectedAdapter)
	h.With("CEC_STUB_OPEN=fail").Beam("key", "up").Want(1, "", detectedAdapter)
	h.With("CEC_STUB_OPEN=fail").Beam("status").Want(0, "", detectedAdapter)
	h.With("CEC_STUB_OPEN=fail").Beam("tv", "status").Want(1, "", detectedAdapter)
	h.With("CEC_STUB_OPEN=fail", "CECTV_ADAPTER=/dev/cec1").Beam("on").Want(1, "", "cectv: couldn't open the adapter /dev/cec1"+cantOpen)
	h.wantSent()
}

func TestAdapters_OpenFailureOnStderr(t *testing.T) {
	h := newTV(t, "auto")
	h.Stub("cec-client", "echo 'unable to open the device on port /dev/cec0' >&2\nexit 1")
	for _, args := range [][]string{{"on"}, {"key", "up"}} {
		h.Beam(args...).Want(1, "", detectedAdapter)
	}
	h.wantUntouched()
}

func TestAdapters_AnAdapterThatNeverOpens(t *testing.T) {
	h := newTV(t, "auto")
	began := time.Now()
	h.With(impatient, "CEC_STUB_HANG=open").Beam("status").Want(1, "", "cectv: cec-client didn't answer (opening the adapter) within 2s\n")
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("it took %v", took)
	}
	h.wantRuns(held)
	h.wantSent()
}

func TestAdapters_ACommandThatNeverAnswers(t *testing.T) {
	h := newTV(t, "auto")
	h.With(impatient, "CEC_STUB_HANG=pow").Beam("status").Want(1, "", "cectv: cec-client didn't answer (pow) within 2s\n")
	h.wantSent("pow 0")
	h.wantStopped(1)
	h.forget()
	h.With(impatient, "CEC_STUB_HANG=tx").Beam("key", "up").Want(1, "", "cectv: cec-client didn't answer (tx) within 2s\n")
	h.wantSent("self", "tx 40:44:01")
	h.wantStopped(1)
}

func TestAdapters_ASingleCommandThatNeverFinishes(t *testing.T) {
	t.Parallel()
	// The open wait and the command's, together (both BEAM_TEST_CEC_WAIT here)
	for _, c := range []struct{ arg, hang, sent string }{{"on", "on", "on 0"}, {"input", "as", "as"}} {
		t.Run(c.arg, func(t *testing.T) {
			h := newTV(t, "auto")
			h.With(impatient, "CEC_STUB_HANG="+c.hang).Beam(c.arg).Want(1, "", "cectv: cec-client didn't finish '"+c.hang+"' within 4s\n")
			h.wantSingle(c.sent)
		})
	}
}

func TestAdapters_Busy(t *testing.T) {
	t.Parallel()
	// Another Beam command has the adapter: nothing runs, and beam says so once it's waited
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"status"}, 1}, // a busy adapter is a failure of aggregate status too (#180)
		{[]string{"on"}, 1}, {[]string{"off"}, 1}, {[]string{"input"}, 1}, {[]string{"vol"}, 1}, {[]string{"mute"}, 1},
		{[]string{"key", "up"}, 1}, {[]string{"play"}, 1},
	} {
		t.Run(name(c.args), func(t *testing.T) {
			h := newTV(t, "auto")
			release := h.holdAdapter()
			h.With(impatient).Beam(c.args...).Want(c.code, "", busy)
			h.wantUntouched()
			release()
			h.Beam("on").Want(0, turnedOn, "") // let go, it works
		})
	}
}

func TestStatus_JSONWhenTheAdapterIsBusy(t *testing.T) {
	h := newTV(t, "auto")
	release := h.holdAdapter()
	defer release()
	h.With(impatient).Beam("status", "--json").Want(0,
		statusJSON(t, `"reachable": true`, `"reachable": false`, `"power": "on"`, `"power": ""`,
			`"name": "TV (HDMI-CEC, auto)"`, `"name": ""`, `"on": true`, `"on": false`), "")
	h.wantUntouched()
}

func TestAdapters_Find(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("tv", "find").Want(0, usb, "")
	h.wantRuns([]string{"-l"})
	h.With("CEC_STUB_ADAPTERS=/dev/cec0,/dev/ttyACM0").Beam("tv", "find").Want(0, "/dev/cec0        Linux\n"+usb, "")
	h.Beam("tv", "find", "--json").Want(0, usbJSON, "")
	h.With(noAdapters).Beam("tv", "find").Want(0, noneFound, "")
	h.With(noAdapters).Beam("tv", "find", "--json").Want(0, "[]\n", "")
	h.Beam("tv", "find", "x").Want(1, "", "cectv: usage: rimokon tv find [--json]\n")
}

// What HDMI-CEC can't do is beam's "can't", exit 2, as for every kind of TV; what beam doesn't
// know is "unknown command", exit 1.

func wantCant(t *testing.T, what string, args ...string) {
	t.Helper()
	t.Run(name(args), func(t *testing.T) {
		h := newTV(t, "auto")
		h.Beam(args...).Want(2, "", "beam: the desk (cec) can't "+what+"\n")
		h.wantUntouched()
	})
}

func TestUnsupported_WhatHDMICECCant(t *testing.T) {
	t.Parallel()
	wantCant(t, "open apps", "app", "netflix")
	wantCant(t, "open a link", "open", "https://example.com")
	wantCant(t, "play a YouTube video", "youtube", "dQw4w9WgXcQ")
	wantCant(t, "show a YouTube search on its screen", "tv", "ytsearch", "x")
	wantCant(t, "play a YouTube video", "tv", "yt", "x")
	wantCant(t, "open apps", "tv", "launch", "x")
	wantCant(t, "list its apps", "tv", "apps")
	wantCant(t, "type", "type", "hi")
	wantCant(t, "cast", "tv", "cast", "x")
	wantCant(t, "show a message", "notify", "hi")
	wantCant(t, "turn its screen off or on", "tv", "screen", "off")
	wantCant(t, "take a screenshot", "shot")
	wantCant(t, "take a screenshot", "peek")
	wantCant(t, "type on an app's letter grid", "gridtype")
	wantCant(t, "open apps", "tv", "app")
}

func TestUnsupported_PairAndClose(t *testing.T) {
	t.Parallel()
	wantCant(t, "pair", "pair")
	wantCant(t, "close apps", "close", "x")
	wantCant(t, "pair", "tv", "pair")
}

func TestUnsupported_Unknown(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("tv", "dance").Want(1, "", "cectv: unknown command 'dance'; see: rimokon tv --help\n")
	h.wantUntouched()
}

func TestUnsupported_AnotherTVByName(t *testing.T) {
	// The TV's name is the one it was asked by
	h := newTV(t, "auto")
	h.ConfigTOML("default = 'desk'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n[tv.den]\nkind = 'cec'\nhost = '/dev/cec1'\n")
	h.Beam("den", "app", "x").Want(2, "", "beam: the den (cec) can't open apps\n")
	h.wantUntouched()
}

func TestUnsupported_AppsAll(t *testing.T) {
	newTV(t, "auto").Beam("apps", "--all").Want(2, "", "beam: the desk (cec) can't list its apps\n")
}

func TestUnsupported_Cast(t *testing.T) {
	newTV(t, "auto").Beam("cast", "movie.mkv").Want(1, "", "beam: desk is controlled over HDMI-CEC, which can't cast; "+
		"cast to another TV: rimokon -t <tv> cast ...\n")
}

func TestUnsupported_Devmode(t *testing.T) {
	// (renew with no TV named renews every LG TV's token: here there's none)
	h := newTV(t, "auto")
	for _, args := range [][]string{{"devmode", "status"}, {"devmode", "renew"}, {"desk", "devmode", "renew"}} {
		h.Beam(args...).Want(1, "", "beam: devmode is for LG webOS TVs only\n")
	}
	h.wantUntouched()
}

func TestUnsupported_Help(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("tv").Want(0, contract.Golden(t, "help.txt"), "")
	h.Beam("tv", "--help").Want(0, contract.Golden(t, "help.txt"), "")
	h.wantUntouched()
}

// twoTVs is a home with desk, current, and other, at 4 on an adapter of its own.
func twoTVs(t *testing.T) *home {
	h := newTV(t, "auto")
	h.ConfigTOML("default = 'desk'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n[tv.other]\naddr = 4\nkind = 'cec'\nhost = '/dev/cec1'\n")
	return h
}

func TestWhichTV_TheCurrentTV(t *testing.T) {
	h := twoTVs(t)
	h.Beam("on").Want(0, turnedOn, "")
	h.wantSingle("on 0")
}

func TestWhichTV_TheTVNamedFirst(t *testing.T) {
	h := twoTVs(t)
	for _, args := range [][]string{{"other", "on"}, {"oth", "on"}, {"-t", "other", "on"}, {"--tv=other", "on"}} {
		h.forget()
		h.Beam(args...).Want(0, turnedOn, "")
		h.wantRuns(onAdapter(single, "/dev/cec1"))
		h.wantSent("on 4")
	}
	h.forget()
	h.Beam("other", "status").Want(0, "tv:      TV (HDMI-CEC, /dev/cec1)\npower:   on\n", "")
	h.wantRuns(onAdapter(held, "/dev/cec1"))
	h.wantSent(withSelf("pow 4", "name 4", "gas")...)
	h.wantStopped(1)
}
