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
		if tc.kind != "sonos" && got.CanPlayPause {
			t.Errorf("%s reported transport controls without a native transport", tc.name)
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
	r := h.with("LGTV_HOST="+h.tvHost).Beam("status", "--json")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("status: %d, %s", r.Code, r.Err)
	}
	var got statusJSON
	must(t, json.Unmarshal([]byte(r.Out), &got))
	if !got.TV.Reachable || !got.TV.On || !got.Setup.Configured {
		t.Errorf("explicit TV override: %+v, setup %+v", got.TV, got.Setup)
	}
}
