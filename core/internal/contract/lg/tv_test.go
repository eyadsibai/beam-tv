//go:build linux || darwin

package lg

// beam tv <command>, the TV's own commands; a speaker linked; and what the Go beam hands
// back to the bash beam.

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// outcome is how a run ended, and the TV after it.
type outcome struct {
	Code     int
	Out, Err string
	Volume   int
	Muted    bool
	Power    string
	App      string
	Toasts   []string
	Launches int
}

// bothWays runs beam with these arguments in the Go beam and in the bash beam
// (BEAM_NO_CORE=1), each with the TV as newTV left it, and fails the test unless both said
// and did the same. It's what the Go beam's run did.
func (h *home) bothWays(args ...string) outcome {
	h.t.Helper()
	once := func(h *home) outcome {
		h.t.Helper()
		h.sim.Set(to{"clear": true, "power": "Active", "volume": 12, "muted": false, "app": liveTV})
		r := h.Home.Beam(args...)
		s := h.state()
		return outcome{r.Code, r.Out, r.Err, s.Volume, s.Muted, s.Power, s.App, s.Toasts, len(s.Launches)}
	}
	inGo, inBash := once(h.inGo()), once(h.inBash())
	if !reflect.DeepEqual(inGo, inBash) {
		h.t.Errorf("beam %s:\nthe Go beam:   %+v\nthe bash beam: %+v", name(args), inGo, inBash)
	}
	return inGo
}

func TestHandedBack_AnotherKindOfTV(t *testing.T) {
	// (Samsung's, Android TV's, Google Cast's, HDMI-CEC's and DLNA's are Go's now: what's left
	// is a kind it doesn't know, which the bash beam says)
	h := newTV(t)
	h.tvs("living", "living", "lg "+h.host, "box", "bose 127.0.0.9")
	for _, args := range [][]string{{"-t", "box", "status"}, {"box", "vol", "5"}, {"-t", "box", "on"}, {"box", "off"}} {
		h.bothWays(args...)
	}
}

func TestHandedBack_AConfigThatUsesItsOwnSettings(t *testing.T) {
	// $TV, set on the line before: the bash beam sources the config in order, so the Go beam
	// hands it back. (A $ in a TV's own line: ADollarInATVsLine.)
	h := newTV(t)
	h.Config("TV=living", `BEAM_TV="$TV"`, `BEAM_TV_living="lg `+h.host+` mac=`+mac+`"`, `BEAM_TV_box="dlna 127.0.0.9"`)
	for _, c := range []struct {
		args []string
		half string // what the bash beam has beam-core do, each time
	}{{[]string{"-t", "box", "status"}, ""}, {[]string{"vol"}, "tv vol"}, {[]string{"off"}, "tv off"}} {
		before := len(h.coreRuns())
		h.bothWays(c.args...)
		// handed back: the Go beam's run, then the bash beam's TV half; then the bash beam's alone
		want := []string{"beam " + name(c.args)}
		if c.half != "" {
			want = append(want, c.half, c.half)
		}
		if ran := h.coreRuns()[before:]; !slices.Equal(ran, want) {
			t.Errorf("beam %s: beam-core ran as %q, want %q", name(c.args), ran, want)
		}
	}
}

func TestHandedBack_ADollarInATVsLine(t *testing.T) {
	// The TV's MAC from a setting before it ($TV_MAC): the Go beam hands it back, as it can't
	// expand it, and both beams do the same with it (the seal lets a $ through in mac= alone:
	// the host is still the line's own, and checked)
	h := newTV(t)
	h.Config("TV_MAC="+mac, "BEAM_TV=living", `BEAM_TV_living="lg `+h.host+` mac=$TV_MAC"`)
	before := len(h.coreRuns())
	h.bothWays("vol")
	if ran := h.coreRuns()[before:]; !slices.Equal(ran, []string{"beam vol", "tv vol", "tv vol"}) {
		t.Errorf("beam vol: beam-core ran as %q, want handed back", ran)
	}
	h.with(noWOL).bothWays("on")
}

func TestHandedBack_TheRest(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"tv", "foreground"}, {"help"}, {"nope", "x"}} {
		h.bothWays(args...)
	}
}

func TestHandedBack_ABeamCoreOlderThanBeamStillWorks(t *testing.T) {
	// A git pull leaves beam newer than beam-core: what counts is the API they agree on
	h := newTV(t)
	later := time.Now().Add(time.Minute)
	for _, f := range []string{"install/bin/beam-core", "install/bin/beam"} {
		info, err := os.Stat(h.Path(f))
		must(t, err)
		if info.ModTime().After(later) {
			later = info.ModTime().Add(time.Minute)
		}
	}
	must(t, os.Chtimes(h.Path("install/bin/beam"), later, later))
	h.inGo().Beam("vol").Want(0, "volume:  12 \n", "")
	h.inBash().Beam("vol").Want(0, "volume:  12 \n", "")
}

func TestHandedBack_NoBeamCoreSaysSoForAnLGTV(t *testing.T) {
	h := newTV(t)
	must(t, os.Remove(h.Path("install/bin/beam-core")))
	h.Home.Beam("vol").WantMatch(1, "", `beam: an LG, Samsung, Android, Google Cast or HDMI-CEC TV's commands are in beam-core, `+
		`which isn't installed beside \S+/beam; install Go and run \./install\.sh in the checkout, or install `+
		`Beam's package\n`)
	if r := h.Home.Beam("help"); r.Code != 0 {
		t.Errorf("beam help: exit %d, %q", r.Code, r.Err)
	}
}

func TestSpeakerLinked_ALinkedSpeaker(t *testing.T) {
	// The same as the bash beam: volume goes to the speaker (nothing answers at its
	// address); status adds its line
	h := newTV(t)
	h.speaker()
	for _, args := range [][]string{{"vol"}, {"mute"}, {"status"}, {"status", "--json"}} {
		if o := h.bothWays(args...); o.Volume != 12 {
			t.Errorf("beam %s: the TV's volume is %d", name(args), o.Volume)
		}
	}
}

func TestSpeakerLinked_ASpeakerTheConfigPicks(t *testing.T) {
	// BEAM_SPEAKER in the config, with none linked to the TV: volume goes to it
	h := newTV(t)
	h.Config("BEAM_TV=living", `BEAM_TV_living="lg `+h.host+`"`, `BEAM_SPEAKER_den="heos `+nowhere+`"`, "BEAM_SPEAKER=den")
	for _, args := range [][]string{{"vol"}, {"mute"}, {"status"}, {"status", "--json"}} {
		if o := h.bothWays(args...); o.Volume != 12 || o.Muted {
			t.Errorf("beam %s: the TV's volume is %d (muted %v)", name(args), o.Volume, o.Muted)
		}
	}
}

func TestTVCommands_StatusIsTheTVsAlone(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "status").Want(0, status, "")
	h.speaker()
	h.Beam("tv", "status").Want(0, status, "")
}

func TestTVCommands_StatusOfATVThatIsOffFails(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "off"})
	h.Beam("tv", "status").WantMatch(1, "", unreachable(h.host))
}

func TestTVCommands_VolumeIsTheTVsWithASpeakerLinked(t *testing.T) {
	h := newTV(t)
	h.speaker()
	h.Beam("tv", "vol", "30").Want(0, "", "")
	h.Beam("tv", "volume").Want(0, "volume:  30 \n", "")
	h.Beam("tv", "mute").Want(0, "", "")
	h.wantVolume(30, true)
}

func TestTVCommands_ScreenOffAndOn(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "screen", "off").Want(0, "", "")
	h.wantPower("Screen Off")
	h.Beam("tv", "screen", "on").Want(0, "", "")
	h.wantPower("Active")
	h.Beam("tv", "screen").Want(1, "", "lgtv: usage: beam tv screen off|on\n")
}

func TestTVCommands_HostAndForeground(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "host").Want(0, h.host+"\n", "")
	h.Beam("tv", "foreground").Want(0, liveTV+"\n", "")
}

func TestTVCommands_AppsAsLgtvListedThem(t *testing.T) {
	h := newTV(t)
	r := h.Beam("tv", "apps", "--json")
	if r.Code != 0 || r.Err != "" || strings.Count(r.Out, "\n") != 1 {
		t.Fatalf("beam tv apps --json: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	var apps []map[string]any
	must(t, json.Unmarshal([]byte(r.Out), &apps))
	var table strings.Builder
	for _, a := range apps {
		_, hasID := a["id"]
		_, hasName := a["name"]
		if len(a) != 2 || !hasID || !hasName {
			t.Errorf("an app listed as %v, want an id and a name", a)
		}
		fmt.Fprintf(&table, "%-28v %v\n", a["name"], a["id"])
	}
	if len(apps) == 0 {
		t.Error("no apps listed")
	}
	h.Beam("tv", "apps").Want(0, table.String(), "")
}

func TestTVCommands_HelpAndAnUnknownCommand(t *testing.T) {
	h := newTV(t)
	r := h.Beam("tv", "--help")
	if r.Code != 0 || r.Err != "" || !strings.HasPrefix(r.Out, "beam tv ") {
		t.Errorf("beam tv --help: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	h.Beam("tv", "frob").Want(1, "", "lgtv: unknown command 'frob'; see: beam tv --help\n")
}

func TestTVCommands_TheBashBeamsTVHalf(t *testing.T) {
	// beam status in the bash beam (BEAM_NO_CORE=1), which asks beam-core for the TV; and in Go
	h := newTV(t)
	h.speaker()
	for which, h := range map[string]*home{"bash": h.inBash(), "go": h.inGo()} {
		h.Beam("status").Want(0, status+"heos:    volume ?\n", "")
		r := h.Beam("status", "--json")
		var got struct {
			TV struct {
				Reachable bool   `json:"reachable"`
				Power     string `json:"power"`
				App       string `json:"app"`
				Volume    any    `json:"volume"`
			} `json:"tv"`
		}
		must(t, json.Unmarshal([]byte(r.Out), &got))
		if r.Code != 0 || !got.TV.Reachable || got.TV.Power != "Active" || got.TV.App != liveTV || got.TV.Volume != 12.0 {
			t.Errorf("%s: beam status --json: exit %d, tv %+v, %q", which, r.Code, got.TV, r.Err)
		}
	}
}

func TestTVCommands_AScenesLines(t *testing.T) {
	h := newTV(t)
	h.scene("evening", "# an evening in\nvol 20\nnotify hello\ntv screen off\n")
	h.Home.Beam("evening").Want(0, "> beam vol 20\n> beam notify hello\n> beam tv screen off\n", "")
	if s := h.state(); s.Volume != 20 || !reflect.DeepEqual(s.Toasts, []string{"hello"}) || s.Power != "Screen Off" {
		t.Errorf("the TV: volume %d, toasts %q, power %q; want 20, [hello], Screen Off", s.Volume, s.Toasts, s.Power)
	}
}

func TestTVCommands_WaitTV(t *testing.T) {
	// beam-core's own, whichever beam: the bash beam has no wait-tv of its own (core_beam)
	h := newTV(t)
	before := len(h.coreRuns())
	h.Home.Beam("wait-tv", "5").Want(0, "waiting for the TV (up to 5s)...\n", "")
	if ran := h.coreRuns()[before:]; !slices.Equal(ran, []string{"beam wait-tv 5"}) {
		t.Errorf("beam-core ran as %q", ran)
	}
}

func TestTVCommands_AnOptionWithoutItsValue(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"-t"}, {"status", "-t"}, {"-s"}} {
		h.bothWays(args...)
	}
}
