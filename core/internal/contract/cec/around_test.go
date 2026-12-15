//go:build linux

package cec

// What beam does around the TV's commands: a linked speaker, what the bash beam still does
// itself (with beam-core doing the TV's half), beam adapters and beam setup.

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// With a speaker linked to the TV, beam status has its line too, and beam vol and mute are the
// speaker's; the pipe, the keys and beam tv vol and mute are the TV's own all the same. The
// bash beam has beam-core do the TV's half (beam-core tv).

// linked is a home whose TV is linked to a speaker nobody answers at.
func linked(t *testing.T) *home {
	h := newTV(t, "auto")
	h.Config("BEAM_TV=desk", `BEAM_TV_desk="cec auto speaker=den"`, `BEAM_SPEAKER_den="heos 127.0.0.9"`)
	return h
}

// wantHalf checks what beam-core was run with: the Go beam, which did it all, or the bash
// beam's parts: the TV's half and, if any, the speaker's and the sleep timers.
func (h *home) wantHalf(args []string, half string, speaker ...string) {
	h.t.Helper()
	want := []string{"beam " + name(args)}
	if !contract.InGo() {
		want = append([]string{"tv " + half}, speaker...)
	}
	if got := slices.Sorted(slices.Values(h.CoreRuns())); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		h.t.Errorf("beam-core ran as %q, want %q in any order", got, want)
	}
}

func TestSpeakerLinked_ThePipe(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"pipe"}, {"tv", "pipe"}} {
		t.Run(name(args), func(t *testing.T) {
			h := linked(t)
			h.Input("key up\n").Beam(args...).Want(0, active+ready, "")
			h.wantHalf(args, "pipe")
			h.wantSent(append(withSelf("pow 0"), press("01")...)...)
		})
	}
}

func TestSpeakerLinked_StatusAndTheTVsVolume(t *testing.T) {
	t.Parallel()
	// beam status asks both; beam tv vol and mute are the TV's own
	for _, c := range []struct {
		args      []string
		half, out string
		sent      []string
		speaker   []string
	}{
		{[]string{"status"}, "status", on + "heos:    volume ?\n", withSelf("pow 0", "name 0", "gas"),
			[]string{"speaker heos 127.0.0.9 status", "beam --sleep-timer status"}},
		{[]string{"tv", "vol", "up"}, "vol up", "", append(withSelf("volup"), press("41")...), nil},
		{[]string{"tv", "mute"}, "mute", "", append(withSelf("gas"), press("65")...), nil},
	} {
		t.Run(name(c.args), func(t *testing.T) {
			h := linked(t)
			h.Beam(c.args...).Want(0, c.out, "")
			h.wantHalf(c.args, c.half, c.speaker...)
			h.wantSent(c.sent...)
		})
	}
}

func TestSpeakerLinked_Keys(t *testing.T) {
	h := linked(t)
	h.Beam("key", "up").Want(0, "", "")
	h.wantHalf([]string{"key", "up"}, "key up")
	h.wantSent(keyed("01")...)
}

// A scene: the bash beam's, which ran each line's TV half; the Go beam's, whose lines are
// runs of beam-core of their own (each its own Go run, not the bash beam's half)
func TestAScene(t *testing.T) {
	h := newTV(t, "auto")
	must(t, os.Mkdir(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/evening", "on\nkey up\nadapters\ntv app x\n", 0o600)
	h.Beam("evening").Want(2, "> beam on\n"+turnedOn+"> beam key up\n> beam adapters\n"+usb+"> beam tv app x\n",
		"beam: the desk (cec) can't open apps\n")
	want := []string{"tv on", "tv key up", "beam adapters", "tv app x"}
	if contract.InGo() {
		want = []string{"beam evening"}
	}
	if runs := h.CoreRuns(); len(runs) < len(want) || !slices.Equal(runs[len(runs)-len(want):], want) {
		t.Errorf("beam-core ran as %q, want %q last", runs, want)
	}
}

func TestBashsOwn_TheKeysTheRemotesAndCompletionsSend(t *testing.T) {
	keys := []string{"UP", "DOWN", "LEFT", "RIGHT", "ENTER", "BACK", "HOME", "MENU", "INFO", "VOLUMEUP", "VOLUMEDOWN",
		"MUTE", "PLAY", "PAUSE", "PLAYPAUSE"}
	completion, err := os.ReadFile(contract.Repo(".local/share/bash-completion/completions/beam"))
	must(t, err)
	offered := regexp.MustCompile(`_beam_cectv_keys="([^"]+)"`).FindSubmatch(completion)
	if offered == nil {
		t.Fatal("the completion offers no keys")
	}
	newTV(t, "auto").Beam(append([]string{"key"}, append(keys, strings.Fields(string(offered[1]))...)...)...).Want(0, "", "")
}

func TestBashsOwn_CastAndFirewall(t *testing.T) {
	h := newTV(t, "auto")
	h.Stub("cast", `echo "cast $*" >>"$HOME/cast-calls"`)
	calls := func() string {
		b, _ := os.ReadFile(h.Path("cast-calls"))
		return string(b)
	}
	h.Beam("cast", "movie.mkv").WantMatch(1, "", `(?s).*can't cast.*`)
	h.Beam("cast", "add", "movie.mkv").WantMatch(1, "", `(?s).*can't cast.*`)
	if calls() != "" {
		t.Errorf("cast ran: %q", calls())
	}
	h.Beam("cast", "status").Want(0, "", "")
	if calls() != "cast status\n" {
		t.Errorf("cast ran as %q", calls())
	}
	// CAST_HOST names a TV that does play: that one gets it
	h.With("CAST_HOST=127.250.250.250").Beam("cast", "movie.mkv")
	if !strings.Contains(calls(), "cast play movie.mkv") {
		t.Errorf("cast ran as %q", calls())
	}
	h.Beam("firewall").Want(0, "desk is controlled over HDMI-CEC, with no network, so there's nothing to let through.\n", "")
}

func TestBashsOwn_WaitTV(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("wait-tv", "5").Want(0, "waiting for the TV (up to 5s)...\n", "")
	h.wantCoreRuns("beam wait-tv 5")
	h.With("CEC_STUB_POWER=standby").Beam("wait-tv", "1").Want(1, "waiting for the TV (up to 1s)...\n",
		"beam: TV didn't come up within 1s\n")
}

// Settings that aren't plain values: the Go beam says which line, and nothing reaches the TV
func TestSettingsThatArentPlain(t *testing.T) {
	if !contract.InGo() {
		t.Skip("the bash beam sources the settings until PR B")
	}
	h := newTV(t, "auto")
	h.Config("A=desk", "BEAM_TV=$A", `BEAM_TV_desk="cec /dev/cec0 addr=4"`)
	h.Beam("on").Want(2, "", "beam: "+h.Path("config/beam/config")+":2: settings are plain values, which Beam "+
		"doesn't run as shell: write it as BEAM_TV=desk\n")
	h.wantRuns()
}

func TestBashsOwn_TheOtherNamesOfItsKind(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"hdmi", "HDMICEC", "cec"} {
		t.Run(kind, func(t *testing.T) {
			h := newTV(t, "auto")
			h.Config("BEAM_TV=desk", `BEAM_TV_desk="`+kind+` auto"`)
			h.Beam("tv", "key", "up").Want(0, "", "")
			h.wantSent(keyed("01")...)
		})
	}
}

func TestBashsOwn_WithoutBeamCore(t *testing.T) {
	h := newTV(t, "auto")
	h.withoutCore()
	const tv = "an LG, Samsung, Android, Google Cast or HDMI-CEC TV's commands are"
	for _, c := range []struct {
		whose string
		args  []string
	}{{tv, []string{"on"}}, {tv, []string{"tv", "key", "up"}}, {"beam wait-tv is", []string{"wait-tv", "5"}}, {"beam adapters is", []string{"adapters"}}} {
		h.Beam(c.args...).WantMatch(1, "", "beam: "+c.whose+" in beam-core, which isn't installed beside [^\n]+\n")
	}
}

func TestBashsOwn_AnotherBeamCoreIsSaidOnce(t *testing.T) {
	// One that has the command: the first with HDMI-CEC (an older one is refused: test_beam.py's
	// CoreApiTests), and a newer one. Said before the TV's half runs, whose stderr beam status
	// --json lets go
	h := newTV(t, "auto")
	h.withoutCore()
	for _, api := range []string{"3", "99"} {
		h.File("install/bin/beam-core", "#!/bin/sh\n[ \"$1\" != --api ] || { echo "+api+"; exit; }\nexec '"+h.Path("install/bin/away")+"' \"$@\"\n", 0o755)
		for _, args := range [][]string{{"status", "--json"}, {"tv", "key", "up"}} {
			h.Beam(args...).WantMatch(0, anything, "beam: warning: [^\n]+\n")
		}
	}
}

func (h *home) beamLog() string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path("state/beam/beam.log"))
	must(h.t, err)
	return string(b)
}

func TestBashsOwn_AnErrorIsTheLogLines(t *testing.T) {
	h := newTV(t, "auto")
	h.With(noAdapters).Beam("on").Want(1, "", noAdapter)
	if log := h.beamLog(); !regexp.MustCompile(` ERROR \[\d+\] (tv )?on: exit 1 in \S+: (cectv: )?no HDMI-CEC adapter found`).MatchString(log) {
		t.Errorf("the log says %q", log)
	}
}

// beam adapters [--json]: the CEC adapters on this computer, with no TV set up too.

func TestAdaptersCommand_ListsThem(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("adapters").Want(0, usb, "")
	h.wantRuns([]string{"-l"})
	h.With("CEC_STUB_ADAPTERS=/dev/cec0,/dev/ttyACM0").Beam("adapters").Want(0, "/dev/cec0        Linux\n"+usb, "")
	h.Beam("adapters", "--json").Want(0, usbJSON, "")
	h.With(noAdapters).Beam("adapters").Want(0, noneFound, "")
	h.With(noAdapters).Beam("adapters", "--json").Want(0, "[]\n", "")
}

func TestAdaptersCommand_WhateverIsSetUp(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("desk", "adapters").Want(0, usb, "")
	h.Beam("-t", "nosuch", "adapters").Want(0, usb, "")
	for _, config := range []string{"", "BEAM_TV=gone\nBEAM_TV_desk=\"cec auto\"", `BEAM_TV_den="lg 127.250.250.250"`,
		"BEAM_TV_desk=\"cec auto\"\nX=$HOME"} {
		h.Config(config)
		h.Beam("adapters").Want(0, usb, "")
	}
	h.Beam("-t", "nosuch", "adapters").Want(0, usb, "")
}

func TestAdaptersCommand_Usage(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("adapters", "x").Want(2, "", "beam: usage: beam adapters [--json]\n")
	h.Beam("adapters", "--json", "x").Want(2, "", "beam: usage: beam adapters [--json]\n")
	h.wantUntouched()
}

func TestAdaptersCommand_Failures(t *testing.T) {
	h := newTV(t, "auto")
	release := h.holdAdapter()
	h.With(impatient).Beam("adapters").Want(1, "", strings.Replace(busy, "cectv", "beam", 1))
	h.wantUntouched()
	release()
	must(t, os.Remove(h.Path("bin/cec-client")))
	h.Beam("adapters").WantMatch(1, "", `beam: cec-client isn't installed\. [^\n]+\n`)
}

func TestAdaptersCommand_ItsLineInTheLog(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("adapters").Want(0, usb, "")
	if log := h.beamLog(); !regexp.MustCompile(`\A\S+ beam-core INFO \[\d+\] adapters: exit 0 in \S+\n\z`).MatchString(log) {
		t.Errorf("the log says %q", log)
	}
}

func TestAdaptersCommand_ABeamCoreFromBeforeIt(t *testing.T) {
	// It hands the command back to the bash beam, which says so rather than ask it again
	h := newTV(t, "auto")
	h.File("install/bin/beam-core", "#!/bin/sh\n[ \"$1\" != --api ] || { echo 1; exit; }\necho \"$*\" >>'"+h.Path("core-runs")+
		"'\nshift\nBEAM_CORE_DECLINED=1 exec '"+h.Path("install/bin/beam")+"' \"$@\"\n", 0o755)
	for _, env := range []string{"BEAM_NO_CORE=", "BEAM_NO_CORE=1"} {
		must(t, os.RemoveAll(h.Path("core-runs")))
		h.With(env).Beam("adapters").WantMatch(1, "", "beam: warning: [^\n]+\n"+
			`beam: beam adapters isn't in this beam-core \([^)]+\); rebuild beam-core: [^\n]+\n`)
		h.wantCoreRuns("beam adapters")
	}
}

// beam setup finds an adapter as beam adapters does and checks the TV as beam tv status does.

// toSetUp is a home with nothing set up. (With BEAM_NO_DISCOVERY the network isn't searched.)
func toSetUp(t *testing.T) *home {
	h := newTV(t, "auto")
	h.Config("")
	return h
}

// wantSaved checks what beam setup saved for the TV it calls name ("": it saved none).
func (h *home) wantSaved(name, value string) {
	h.t.Helper()
	b, err := os.ReadFile(h.Path("config/beam/config"))
	must(h.t, err)
	saved := ""
	if m := regexp.MustCompile(`(?m)^BEAM_TV_` + name + `=['"]?([^'"\n]*)['"]?$`).FindSubmatch(b); m != nil {
		saved = string(m[1])
	}
	if saved != value {
		h.t.Errorf("BEAM_TV_%s is %q, want %q, in %q", name, saved, value, b)
	}
}

func contains(s string) string { return "(?s).*" + regexp.QuoteMeta(s) + ".*" }

const anything = "(?s).*"

func TestSetup_ItOffersTheTVOnTheAdapter(t *testing.T) {
	h := toSetUp(t)
	h.Beam("setup").WantMatch(0, contains("HDMI-CEC"), contains("the TV answers over HDMI-CEC"))
	h.wantSaved("cec", "cec auto")
	h.wantCoreRuns("beam setup")
	// run again, it knows the TV it set up
	h.Beam("setup").WantMatch(0, contains("[set up as cec]"), anything)
	h.wantSaved("cec2", "")
}

func TestSetup_WithAnotherTVCurrent(t *testing.T) {
	// The one it has just set up is the one it asks, not the current one (which answers nothing)
	h := toSetUp(t)
	h.Config("BEAM_TV=bed", `BEAM_TV_bed="samsung 127.250.250.250"`)
	h.Beam("setup").WantMatch(0, anything, contains("the TV answers over HDMI-CEC"))
	h.wantSaved("cec", "cec auto")
}

func TestSetup_TheFirewallIsntItsBusiness(t *testing.T) {
	// It isn't cast to, so a firewall that's on isn't mentioned
	h := toSetUp(t)
	h.Stub("ufw", "exit 1")
	h.Stub("systemctl", `[ "$*" = "is-active -q ufw" ]`)
	r := h.Beam("setup")
	r.WantMatch(0, anything, anything)
	h.wantSaved("cec", "cec auto")
	if strings.Contains(r.Out+r.Err, "firewall") {
		t.Errorf("it speaks of the firewall: %q, %q", r.Out, r.Err)
	}
}

func TestSetup_OneSetUpBeforeThatDoesntAnswer(t *testing.T) {
	// It keeps its line, what's on it and its place
	h := toSetUp(t)
	const config = "BEAM_TV=desk\nBEAM_TV_desk='cec auto addr=4 speaker=den'\nBEAM_TV_bed='samsung 127.250.250.250'\n" +
		"BEAM_SPEAKER_den='heos 127.250.250.251'\n"
	h.File("config/beam/config", config, 0o600)
	h.With("CEC_STUB_POWER=unknown").Beam("setup").WantMatch(0, contains("[set up as desk]"), contains("turn on CEC in its settings"))
	b, err := os.ReadFile(h.Path("config/beam/config"))
	must(t, err)
	if string(b) != config {
		t.Errorf("the config is %q, want %q", b, config)
	}
}

func TestSetup_TwoAdapters(t *testing.T) {
	h := toSetUp(t)
	two := h.With("CEC_STUB_ADAPTERS=/dev/cec0,/dev/ttyACM0")
	two.Beam("setup").WantMatch(1, anything, contains("found 2 TVs"))
	two.Beam("setup", "/dev/ttyACM0").WantMatch(0, anything, anything)
	h.wantSaved("cec", "cec /dev/ttyACM0")
	// the other adapter unplugged: setup still knows the TV saved under this one's port
	h.With("CEC_STUB_ADAPTERS=/dev/ttyACM0").Beam("setup").WantMatch(0, contains("[set up as cec]"), anything)
	h.wantSaved("cec2", "")
}

func TestSetup_ATVThatDoesntAnswerYet(t *testing.T) {
	h := toSetUp(t)
	h.With("CEC_STUB_POWER=unknown").Beam("setup").WantMatch(0, anything, contains("turn on CEC in its settings"))
	h.wantSaved("cec", "cec auto")
}

func TestSetup_NoAdapterNoCecClientOrNoBeamCore(t *testing.T) {
	h := toSetUp(t)
	h.With(noAdapters).Beam("setup").WantMatch(1, anything, contains("no TV found"))
	release := h.holdAdapter() // beam adapters fails: no TV there, as none found
	h.With(impatient).Beam("setup").WantMatch(1, anything, contains("no TV found"))
	release()
	back := h.withoutCore()
	h.Beam("setup").WantMatch(1, anything, contains("beam setup is in beam-core, which isn't installed"))
	back()
	must(t, os.Remove(h.Path("bin/cec-client")))
	must(t, os.RemoveAll(h.Path("core-runs")))
	h.Beam("setup").WantMatch(1, anything, contains("no TV found"))
	h.wantCoreRuns("beam setup")
}
