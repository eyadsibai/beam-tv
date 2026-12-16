//go:build linux || darwin

package samsung

// beam tv <command>, the commands beam keeps in bash or hands back to it, and the two beams
// doing the same.

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// bothWays runs beam with these arguments the Go beam's way and all in bash, each with the TV
// as it was, and returns what beam-core ran as for the first, and what's wrong: a difference
// in what beam printed or the TV got, or that the bash beam didn't have beam-core do half
// ("": it's to do nothing).
func (h *home) bothWays(half string, args ...string) (ran []string, wrong string) {
	h.t.Helper()
	type outcome struct {
		code     int
		out, err string
		tv       map[string]any
	}
	once := func(h *home) (o outcome, ran []string) {
		h.sim.Set(to{"clear": true, "power": "on", "volume": 15, "muted": false, "app": ""})
		before := len(h.coreRuns())
		r := h.Home.Beam(args...)
		o = outcome{code: r.Code, out: r.Out, err: r.Err}
		var all map[string]any
		h.sim.State(&all)
		o.tv = map[string]any{}
		for _, k := range []string{"keys", "launches", "volume", "muted", "power", "prompts", "app_list_asks"} {
			o.tv[k] = all[k]
		}
		return o, h.coreRuns()[before:]
	}
	inGo, ran := once(h.inGo())
	inBash, halves := once(h.inBash())
	var want []string
	if half != "" {
		want = []string{"tv " + half}
	}
	switch {
	case len(ran) == 0:
		wrong = "beam-core never ran"
	case len(halves) != len(want) || !slices.Equal(halves, want):
		wrong = fmt.Sprintf("the bash beam ran beam-core as %q, want %q", halves, want)
	case !reflect.DeepEqual(inGo, inBash):
		wrong = fmt.Sprintf("the Go beam: %+v\nthe bash beam: %+v", inGo, inBash)
	}
	return ran, wrong
}

func TestTVCommands_BothWays(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"play"}, {"open", "https://example.com/"}, {"youtube", video}, {"yt", video}, {"notify", "hi"},
		{"pair"}, {"pipe"}, {"close", "x"}, {"type", "x"}, {"shot"}, {"vol"}, {"vol", "33"}, {"volume", "up"}, {"mute"}, {"unmute"},
		{"key", "up", "back"}, {"key"}, {"app", "netflix"}, {"app"}, {"apps"}, {"apps", "--json"}, {"input"}, {"hdmi", "2"},
		{"status"}, {"host"}, {"screen", "off"}, {"cast"}, {"frob"}, {"--help"}, {"help"}, {"on"}, {"off"}, {"remote"}, {"pair", nowhere}} {
		t.Run(name(args), func(t *testing.T) {
			ran, wrong := newTV(t).bothWays(name(args), append([]string{"tv"}, args...)...)
			if want := []string{"beam tv " + name(args)}; wrong != "" || !slices.Equal(ran, want) {
				t.Errorf("beam-core ran as %q, want %q; %s", ran, want, wrong)
			}
		})
	}
}

func TestTVCommands_BeamsOwnBothWays(t *testing.T) {
	t.Parallel()
	// What the bash beam keeps (in a scene, say) has beam-core do the TV's part
	for _, c := range []struct {
		half string
		args []string
	}{
		{"status", []string{"status"}}, {"vol", []string{"vol"}}, {"vol 20", []string{"vol", "20"}}, {"mute", []string{"mute"}},
		{"on", []string{"on"}}, {"off", []string{"off"}}, {"key up", []string{"key", "up"}}, {"app x", []string{"app", "x"}},
		{"apps --json", []string{"apps", "--all"}}, {"apps --json", []string{"apps", "--all", "--json"}},
		{"youtube " + video, []string{"youtube", video}}, {"pipe", []string{"pipe"}},
	} {
		t.Run(name(c.args), func(t *testing.T) {
			if _, wrong := newTV(t).bothWays(c.half, c.args...); wrong != "" {
				t.Error(wrong)
			}
		})
	}
}

func TestTVCommands_ATVThatWontListItsApps(t *testing.T) {
	h := newTV(t)
	h.sim.Set(listError)
	h.Beam("tv", "apps").Want(0, table(known), "")
	for _, h := range h.beams() {
		h.Beam("tv", "apps", "--json").Want(0, toolJSON(false, known), "")
		h.Beam("apps", "--all").Want(2, "", cant("list its apps"))
		h.Beam("apps", "--all", "--json").Want(2, "", cant("list its apps"))
	}
}

func TestTVCommands_AppsWithNoAddress(t *testing.T) {
	// The IDs Beam knows are a guess about a TV that's there: with no address, an error
	h := newTV(t)
	h.Config("BEAM_TV=living", `BEAM_TV_living="samsung"`)
	for _, args := range [][]string{{"tv", "apps"}, {"tv", "apps", "--json"}, {"apps", "--all"}} {
		for _, h := range h.beams() {
			h.Beam(args...).Want(1, "", "samsungtv: no TV set up yet. Run: beam setup\n")
		}
	}
}

func TestTVCommands_AppsAsJSON(t *testing.T) {
	newTV(t).Beam("tv", "apps", "--json").Want(0, toolJSON(true, listed), "")
}

func TestTVCommands_WithASpeakerLinked(t *testing.T) {
	// The TV's own volume, not the speaker's
	h := newTV(t)
	h.speaker()
	louder := strings.Replace(on, "15", "31", 1)
	for _, h := range h.beams() {
		h.sim.Set(to{"volume": 15, "muted": false})
		h.Beam("tv", "vol").Want(0, "15\n", "")
		h.Beam("tv", "vol", "31").Want(0, "", "")
		h.Beam("tv", "mute").Want(0, "", "")
		if s := h.state(); s.Volume != 31 || !s.Muted {
			t.Errorf("the TV is at %d, muted: %v", s.Volume, s.Muted)
		}
		h.Beam("tv", "unmute").Want(0, "", "")
		if h.state().Muted {
			t.Error("the TV is still muted")
		}
		h.Beam("tv", "status").Want(0, louder, "")
	}
	// and beam status has the speaker's part too, all of it Go's
	before := len(h.coreRuns())
	h.inGo().Beam("status").Want(0, louder+"heos:    volume ?\n", "")
	if ran := h.coreRuns()[before:]; !slices.Equal(ran, []string{"beam status"}) {
		t.Errorf("beam-core ran as %q, want [\"beam status\"]", ran)
	}
}

func TestTVCommands_EveryNameOfTheKind(t *testing.T) {
	h := newTV(t)
	for _, kind := range []string{"samsung", "samsungtv", "tizen", "Samsung"} {
		h.Config("BEAM_TV=living", `BEAM_TV_living="`+kind+" "+h.host+`"`)
		h.Beam("tv", "host").Want(0, h.host+"\n", "")
	}
}

func TestTVCommands_StatusInStandbyExits1(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	for _, h := range h.beams() {
		h.Beam("tv", "status").Want(1, standby, "")
	}
}

func TestTVCommands_Help(t *testing.T) {
	h := newTV(t)
	ran, wrong := h.bothWays("--help", "tv", "--help")
	if wrong != "" || !slices.Equal(ran, []string{"beam tv --help"}) {
		t.Errorf("beam-core ran as %q; %s", ran, wrong)
	}
	help := h.Beam("tv", "--help").Out
	if !strings.Contains(help, "On a Samsung Tizen TV") || strings.Contains(help, "samsungtv") {
		t.Errorf("the help is %q", help)
	}
	h.Home.Beam("tv").Want(0, help, "")
}

func TestTVCommands_Host(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "host").Want(0, h.host+"\n", "")
	h.with("SAMSUNGTV_HOST="+nowhere).Beam("tv", "host").Want(0, nowhere+"\n", "")
}

func TestTVCommands_Cast(t *testing.T) {
	newTV(t).Beam("tv", "cast").Want(1, "", "samsungtv: usage: beam tv cast <file|dir|url>...   (see: cast --help)\n")
}

func TestTVCommands_FindIsBeamDiscover(t *testing.T) {
	h := newTV(t)
	discover := h.Home.Beam("discover")
	if !strings.Contains(discover.Err, "not searching the network (BEAM_NO_DISCOVERY is set)") {
		t.Errorf("beam discover said %q", discover.Err)
	}
	for _, h := range h.beams() {
		h.Home.Beam("tv", "find").Want(discover.Code, discover.Out, discover.Err)
	}
}

func TestTVCommands_AScene(t *testing.T) {
	h := newTV(t)
	must(t, os.Mkdir(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/movie", "tv vol 21\nkey up\napp netflix\n", 0o600)
	h.Home.Beam("movie").Want(0, "> beam tv vol 21\n> beam key up\n> beam app netflix\nlaunched Netflix\n", "")
	if v := h.state().Volume; v != 21 {
		t.Errorf("the volume is %d, want 21", v)
	}
	h.wantKeys("KEY_UP")
	h.wantLaunches(overREST("3201907018807"))
}

func TestTVCommands_WaitTV(t *testing.T) {
	h := newTV(t)
	h.Home.Beam("wait-tv", "5").Want(0, "waiting for the TV (up to 5s)...\n", "")
	h.sim.Set(to{"power": "standby"}) // answers, but isn't on
	h.Home.Beam("wait-tv", "1").Want(1, "waiting for the TV (up to 1s)...\n", "beam: TV didn't come up within 1s\n")
}

func TestTVCommands_TheFavouritesAskTheTV(t *testing.T) {
	// beam apps asks the TV for its list (the bash beam had beam tv apps --json do it)
	h := newTV(t)
	r := h.Home.Beam("apps", "--json", "--refresh")
	var said struct {
		Apps []struct {
			Label, ID string
			Available bool
		}
	}
	decode(t, r.Out, &said)
	found := false
	for _, a := range said.Apps {
		found = found || a.Label == "Netflix" && a.ID == "3201907018807" && a.Available
	}
	if r.Code != 0 || !found {
		t.Errorf("exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	h.wantListAsks(1)
}

func TestTVCommands_WithoutBeamCore(t *testing.T) {
	// Said, for each thing the bash beam does itself, rather than a command not found
	h := newTV(t)
	must(t, os.Remove(h.Path("install/bin/beam-core")))
	const tv = "an LG, Samsung, Android, Google Cast or HDMI-CEC TV's commands are"
	for _, c := range []struct {
		args  []string
		whose string
	}{{[]string{"vol"}, tv}, {[]string{"tv", "key", "up"}, tv}, {[]string{"wait-tv", "1"}, "beam wait-tv is"}} {
		h.Home.Beam(c.args...).WantMatch(1, "", "(?s)beam: "+regexp.QuoteMeta(c.whose)+" in beam-core, which isn't installed.*")
	}
}

func TestHandedBack_WhatOnlyBashSays(t *testing.T) {
	// The Go beam's words for these would differ, so the same words mean it handed them back
	h := newTV(t)
	for _, args := range [][]string{{"youtube", "search", "--on-tv", "cats"}} {
		ran, wrong := h.bothWays("", args...)
		if want := []string{"beam " + name(args)}; wrong != "" || !slices.Equal(ran, want) {
			t.Errorf("beam-core ran as %q, want %q; %s", ran, want, wrong)
		}
		if h.Home.Beam(args...).Code == 0 {
			t.Errorf("beam %s worked", name(args))
		}
	}
}

// devmode is an LG TV's: the Go beam says so itself, as the bash beam did (and refusals'
// TestDevmodeIsLGsAlone, for every kind)
func TestTVCommands_Devmode(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"devmode"}, {"devmode", "renew"}, {"devmode", "renew", "--quiet"}} {
		ran, wrong := h.bothWays("", args...)
		if want := []string{"beam " + name(args)}; wrong != "" || !slices.Equal(ran, want) {
			t.Errorf("beam-core ran as %q, want %q; %s", ran, want, wrong)
		}
		h.Home.Beam(args...).Want(1, "", "beam: devmode is for LG webOS TVs only\n")
	}
}

// What bothWays must catch: a beam-core that answers itself, and one that isn't asked.

func TestHandedBack_ABeamCoreThatDoesNothingFailsThem(t *testing.T) {
	h := newTV(t)
	h.File("install/bin/beam-core", "#!/bin/sh\n[ \"$1\" != --api ] || exec sed -n 's/^BEAM_CORE_API=//p' '"+h.Path("install/bin/beam")+
		"'\necho \"$*\" >>'"+h.Path("core-runs")+"'\n", 0o755)
	if _, wrong := h.bothWays("", "devmode"); !strings.HasPrefix(wrong, "the Go beam:") {
		t.Errorf("it found %q", wrong)
	}
}

func TestHandedBack_NoBeamCoreFailsThem(t *testing.T) {
	h := newTV(t)
	must(t, os.Remove(h.Path("install/bin/beam-core")))
	if _, wrong := h.bothWays("", "devmode"); wrong != "beam-core never ran" {
		t.Errorf("it found %q", wrong)
	}
}
