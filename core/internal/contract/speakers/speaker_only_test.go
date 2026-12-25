//go:build linux || darwin

package speakers

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestSpeakerOnlyStatus(t *testing.T) {
	h := newSpeakers(t)
	h.ConfigTOML(strings.Join(h.speakerLines(), "\n"))
	h.Stub("tv-screen", `echo '{"unexpected":true}'`)
	status := func(args ...string) statusJSON {
		t.Helper()
		r := h.Beam(append(args, "status", "--json")...)
		if r.Code != 0 || r.Err != "" {
			t.Fatalf("status: %d, %s", r.Code, r.Err)
		}
		var got statusJSON
		must(t, json.Unmarshal([]byte(r.Out), &got))
		if !got.Setup.Configured || got.TV.ID != "" || got.TV.Reachable || len(got.TVs) != 0 || string(got.Screen) != "{}" {
			t.Errorf("speaker-only setup: %+v, TV %+v, screen %s", got.Setup, got.TV, got.Screen)
		}
		var names, selected []string
		for _, entry := range got.Speakers {
			names = append(names, entry.ID)
			if entry.Current {
				selected = append(selected, entry.ID)
			}
		}
		if !slices.Equal(names, []string{"arc", "den", "study", "upstairs"}) || !slices.Equal(selected, []string{got.Speaker.ID}) {
			t.Errorf("list %v, selected %v, current %s", names, selected, got.Speaker.ID)
		}
		return got
	}
	want(t, "default speaker", status().Speaker.ID, "arc")
	for _, tc := range []struct {
		name, kind string
		volume     int
	}{{"arc", "sonos", 25}, {"den", "heos", 30}, {"study", "musiccast", 50}} {
		got := status("-s", tc.name).Speaker
		if got.ID != tc.name || got.Kind != tc.kind || !got.Reachable || got.Volume == nil || *got.Volume != tc.volume {
			t.Errorf("selected %s: %+v", tc.name, got)
		}
		if got.CanPlayPause != (tc.kind == "sonos") {
			t.Errorf("%s transport capability = %t, want %t", tc.name, got.CanPlayPause, tc.kind == "sonos")
		}
		h.ok("", "-s", tc.name, "vol", "34")
		h.ok("", "-s", tc.name, "mute")
		got = status("-s", tc.name).Speaker
		if got.Volume == nil || *got.Volume != 34 || !got.Muted {
			t.Errorf("after volume/mute: %+v", got)
		}
		h.ok("", "-s", tc.name, "unmute")
		if status("-s", tc.name).Speaker.Muted {
			t.Error("still muted")
		}
	}
}

func TestOneSpeakerIsACompleteSetup(t *testing.T) {
	h := newSpeakers(t)
	for _, table := range h.speakerLines() {
		h.ConfigTOML(table)
		r := h.Beam("status", "--json")
		if r.Code != 0 || r.Err != "" {
			t.Fatalf("status: %d, %s", r.Code, r.Err)
		}
		var got statusJSON
		must(t, json.Unmarshal([]byte(r.Out), &got))
		if !got.Setup.Configured || len(got.TVs) != 0 || len(got.Speakers) != 1 ||
			!got.Speaker.Reachable || got.Speaker.ID != got.Speakers[0].ID || !got.Speakers[0].Current {
			t.Errorf("single-speaker setup: %s", r.Out)
		}
	}
}

// An explicit host is still a TV, even when there is no saved TV table.
func TestSpeakerOnlyStatusRespectsLGHostOverride(t *testing.T) {
	h := newHome(t)
	h.ConfigTOML(strings.Join(h.speakerLines(), "\n"))
	if r := h.with("LGTV_HOST="+h.tvHost).Beam("tv", "status"); r.Code != 0 { // pairs: the JSON doesn't
		t.Fatalf("tv status: %d, %s", r.Code, r.Err)
	}
	r := h.with("LGTV_HOST="+h.tvHost).Beam("status", "--json")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("status: %d, %s", r.Code, r.Err)
	}
	var got statusJSON
	must(t, json.Unmarshal([]byte(r.Out), &got))
	if !got.TV.Reachable || !got.TV.On || !got.Setup.Configured || got.Speaker.ID != "" {
		t.Errorf("explicit TV override: %+v, setup %+v, speaker %s", got.TV, got.Setup, got.Speaker.ID)
	}
	h.with("LGTV_HOST="+h.tvHost).ok("volume:  12 \n", "vol")
	// A user-file override takes the same precedence as it does for TV commands.
	h.ConfigTOML(strings.Join(append(h.speakerLines(), "[environment]\nLGTV_HOST = '"+h.tvHost+"'\n"), "\n"))
	h.ok("volume:  12 \n", "vol")
	want(t, "unlinked speaker volume", h.sonos.State().Volume, 25)
}

// The existing Omarchy panel sends unqualified audio commands. In a home
// without a TV, they must reach the same speaker as the default status.
func TestSpeakerOnlyDefaultAudio(t *testing.T) {
	h := newSpeakers(t)
	h.ConfigTOML(strings.Join(h.speakerLines(), "\n"))
	h.ok("25\n", "vol")
	h.ok("", "vol", "31")
	h.ok("", "mute")
	want(t, "first speaker volume", h.sonos.State().Volume, 31)
	want(t, "first speaker mute", h.sonos.State().Muted, true)
	want(t, "other speaker volume", h.heos.State().Volume[pid], 30)
	h.ok("", "unmute")
	want(t, "unmuted", h.sonos.State().Muted, false)
}

// A saved selection is an exact target, even if another room has a matching prefix.
func TestExactSpeakerSelectionDoesNotRetarget(t *testing.T) {
	h := newSpeakers(t)
	h.ConfigTOML(speakerTable("arc2", "sonos", loopback))
	h.ok("25\n", "-s", "=arc2", "vol")
	h.failsWith(2, "beam: no speaker called 'arc' (known: arc2)\n", "-s", "=arc", "mute")
	h.failsWith(2, "beam: no speaker called 'arc' (known: arc2)\n", "-s", "=arc", "status", "--json")
	want(t, "remaining speaker was not muted", h.sonos.State().Muted, false)
	h.ok("", "-s", "arc", "mute") // ordinary CLI prefixes still work
	want(t, "ordinary prefix", h.sonos.State().Muted, true)
}

func TestExactTVSelectionDoesNotRetarget(t *testing.T) {
	h := newHome(t)
	h.ConfigTOML("default = 'living2'\n[tv.living2]\nkind = 'lg'\nhost = '" + h.tvHost + "'\n")
	h.failsWith(2, "beam: no TV called 'living' (known: living2)\n", "-t", "=living", "tv", "mute")
	h.tvUntouched()
}

func TestExactSpeakerWithoutHostDoesNotFallBackToTV(t *testing.T) {
	h := newHome(t)
	h.configured("", []string{"[speaker.arc]\nkind = 'sonos'\n"})
	h.fails("beam: speaker 'arc' has no address; set host in its [speaker.arc] table\n", "-s", "=arc", "mute")
	h.tvUntouched()
	h.ConfigTOML("[speaker.arc]\nkind = 'sonos'\n")
	h.fails("beam: speaker 'arc' has no address; set host in its [speaker.arc] table\n", "mute")
}

// The exact commands the Mac independent speaker controls use. Native transport
// from #460 must work without the optional soco-cli stub.
func TestSpeakerOnlyNativeSonosPlayPause(t *testing.T) {
	h := newSpeakers(t)
	h.ConfigTOML(h.speakerLines()[0])
	r := h.Beam("-s", "=arc", "status", "--json")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("status: %d, %s", r.Code, r.Err)
	}
	var got statusJSON
	must(t, json.Unmarshal([]byte(r.Out), &got))
	if !got.Setup.Configured || got.Speaker.ID != "arc" || !got.Speaker.CanPlayPause {
		t.Fatalf("native transport capability absent: %+v", got.Speaker)
	}
	h.ok("", "-s", "=arc", "sonos", "pause")
	want(t, "paused", h.sonos.State().Playback, "PAUSED_PLAYBACK")
	h.ok("", "-s", "=arc", "sonos", "play")
	want(t, "playing", h.sonos.State().Playback, "PLAYING")
}
