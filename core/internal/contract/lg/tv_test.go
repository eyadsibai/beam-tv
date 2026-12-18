//go:build linux || darwin

package lg

// beam tv <command>, the TV's own commands and a linked speaker.

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCommands_UnknownTVKind(t *testing.T) {
	h := newTV(t)
	h.tvs("living", "living", "lg "+h.host, "box", "bose "+nowhere)
	for _, args := range [][]string{{"-t", "box", "status"}, {"box", "vol", "5"}, {"-t", "box", "on"}, {"box", "off"}} {
		h.Beam(args...).Want(1, "", "beam: TV 'box' has an unknown kind 'bose' (lg, samsung, androidtv, chromecast, dlna or cec)\n")
	}
}

// Settings that aren't plain values (a $TV set on the line before, a MAC from a setting before
// it): the Go beam says which line, and how to write it, and nothing reaches the TV.
func TestSettingsThatArentPlain(t *testing.T) {
	h := newTV(t)
	before := h.state()
	conf := h.Path("config/beam/config")
	h.Config("TV=living", `BEAM_TV="$TV"`, `BEAM_TV_living="lg `+h.host+` mac=`+mac+`"`, `BEAM_TV_box="dlna 127.0.0.9"`)
	for _, args := range [][]string{{"-t", "box", "status"}, {"vol"}, {"off"}} {
		h.Beam(args...).Want(2, "", "beam: "+conf+":2: settings are plain values, which Beam doesn't run as shell: "+
			"write it as BEAM_TV=living\n")
	}
	h.Config("TV_MAC="+mac, "BEAM_TV=living", `BEAM_TV_living="lg `+h.host+` mac=$TV_MAC"`)
	for _, args := range [][]string{{"vol"}, {"on"}} {
		h.Beam(args...).Want(2, "", "beam: "+conf+":3: settings are plain values, which Beam doesn't run as shell: "+
			`write it as BEAM_TV_living="lg `+h.host+` mac=`+mac+`"`+"\n")
	}
	if after := h.state(); after.Registrations != before.Registrations || after.Power != before.Power || after.Volume != before.Volume {
		t.Errorf("invalid settings reached the TV: before %+v after %+v", before, after)
	}
}

func TestSpeakerLinked_ALinkedSpeaker(t *testing.T) {
	// Volume goes to the speaker (nothing answers at its
	// address); status adds its line
	h := newTV(t)
	h.speaker()
	h.wantSpeakerCommands()
}

func TestSpeakerLinked_ASpeakerTheConfigPicks(t *testing.T) {
	// BEAM_SPEAKER in the config, with none linked to the TV: volume goes to it
	h := newTV(t)
	h.Config("BEAM_TV=living", `BEAM_TV_living="lg `+h.host+`"`, `BEAM_SPEAKER_den="heos `+nowhere+`"`, "BEAM_SPEAKER=den")
	h.wantSpeakerCommands()
}

func (h *home) wantSpeakerCommands() {
	h.t.Helper()
	err := "speaker: (?:can't reach 127\\.0\\.0\\.9 \\(HEOS, port 1255\\): [^\\n]+|127\\.0\\.0\\.9 didn't answer \\(HEOS, port 1255\\))\\n"
	for _, args := range [][]string{{"vol"}, {"mute"}} {
		h.Beam(args...).WantMatch(1, "", err)
		h.wantVolume(12, false)
	}
	h.Beam("status").Want(0, status+"heos:    volume ?\n", "")
	r := h.Beam("status", "--json")
	r.WantMatch(0, "(?s).*", "")
	var got struct {
		Speaker struct {
			ID        string
			Kind      string
			Reachable bool
		}
	}
	must(h.t, json.Unmarshal([]byte(r.Out), &got))
	if got.Speaker.ID != "den" || got.Speaker.Kind != "heos" || got.Speaker.Reachable {
		h.t.Errorf("beam status --json: speaker %+v", got.Speaker)
	}
	h.wantVolume(12, false)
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

func TestTVCommands_StatusWithLinkedSpeaker(t *testing.T) {
	h := newTV(t)
	h.speaker()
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
		t.Errorf("beam status --json: exit %d, tv %+v, %q", r.Code, got.TV, r.Err)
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
	// Wait for the TV to answer.
	h := newTV(t)
	h.Home.Beam("wait-tv", "5").Want(0, "waiting for the TV (up to 5s)...\n", "")
}

func TestCommands_HelpAndUnknown(t *testing.T) {
	h := newTV(t)
	r := h.Beam("help")
	if r.Code != 0 || r.Out == "" || r.Err != "" {
		t.Errorf("beam help: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	h.Beam("nope", "x").Want(1, "", "beam: unknown command or scene 'nope' (beam --help, beam scenes)\n")
}
