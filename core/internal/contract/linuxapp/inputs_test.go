//go:build linux

package linuxapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Another input's on the TV: the remote offers the inputs, and only then (#264). What it offers is
// what `status --remote-controls` says of what's on; the keys stay where they are.
func TestRemoteOffersTheInputsWhileOneIsOn(t *testing.T) {
	s := &controls{newSmoke(t), map[string]int{}}
	s.copyApp()
	s.withLook()
	on := func(tv, mode, control string) {
		t.Helper()
		var status map[string]any
		if err := json.Unmarshal([]byte(fakeStatus), &status); err != nil {
			t.Fatal(err)
		}
		status["tv"].(map[string]any)["id"] = tv
		status["tvs"] = []any{map[string]any{"id": "living_room", "kind": "lg"}, map[string]any{"id": "den", "kind": "lg"}}
		if mode != "" { // an older Rimokon doesn't say
			controls := []any{}
			if control != "" {
				controls = append(controls, map[string]any{"action": control, "enabled": true})
			}
			status["contextual"] = map[string]any{"mode": mode, "target": tv, "route": "tv", "controls": controls}
		}
		text, err := json.Marshal(status)
		if err != nil {
			t.Fatal(err)
		}
		s.write("new", string(text), 0600)
		if err := os.Rename(filepath.Join(s.home, "new"), filepath.Join(s.home, "status-"+tv+".json")); err != nil {
			t.Fatal(err)
		}
		if s.proc != nil {
			s.call("testAsk")
		}
	}
	on("living_room", "", "")
	on("den", "basic", "")
	s.start("remote")
	s.waitFor("connection", func(state appState) bool { return state.Connected })
	with := func(what string, buttons ...string) looked {
		t.Helper()
		return s.sees("remote", what, func(l looked) bool {
			return len(l.Keys) > 0 && l.Keys[0].Width > 0 && slices.Contains(l.Buttons, "Netflix") &&
				!slices.ContainsFunc([]string{"Inputs", "Game Console", "PC (nothing connected)"}, func(b string) bool { return slices.Contains(l.Buttons, b) != slices.Contains(buttons, b) })
		})
	}
	before := with("no inputs with an older Rimokon")

	on("living_room", "hdmi", "inputs")
	if now := with("the inputs' button", "Inputs"); !reflect.DeepEqual(now.Keys, before.Keys) {
		t.Errorf("the keys moved from\n%v to\n%v", before.Keys, now.Keys)
	}
	s.one("testPress", "remote", "Inputs")
	if now := with("the inputs", "Inputs", "Game Console", "PC (nothing connected)"); !reflect.DeepEqual(now.Keys, before.Keys) {
		t.Errorf("with the list, the keys moved from\n%v to\n%v", before.Keys, now.Keys)
	}
	s.one("testPress", "remote", "PC (nothing connected)")
	with("the list closed by a choice", "Inputs")
	requireCalls(t, s.smoke, "beam -t =living_room tv input --json", "beam -t =living_room tv input --exact HDMI_2")

	// Pressed again, the list closes; what's on changes, it's gone, and a late answer doesn't bring it back
	s.one("testPress", "remote", "Inputs")
	with("the inputs again", "Inputs", "Game Console", "PC (nothing connected)")
	s.one("testPress", "remote", "Inputs")
	with("the list closed", "Inputs")
	s.write("hold-inputs", "", 0600)
	s.one("testPress", "remote", "Inputs")
	on("living_room", "youtube", "search_youtube")
	with("no inputs under YouTube")
	if err := os.Remove(filepath.Join(s.home, "hold-inputs")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	with("no late list")
	on("living_room", "hdmi", "inputs")
	with("the button alone, back on an input", "Inputs")

	// A TV that won't say has its own words shown
	s.write("refuse-inputs", "", 0600)
	s.one("testPress", "remote", "Inputs")
	s.sees("remote", "the TV's refusal", func(l looked) bool { return strings.Contains(strings.Join(l.Texts, "\n"), "the TV is busy") })
	if err := os.Remove(filepath.Join(s.home, "refuse-inputs")); err != nil {
		t.Fatal(err)
	}

	// Another TV: the list of the one before goes at once
	s.one("testPress", "remote", "Inputs")
	with("the inputs once more", "Inputs", "Game Console", "PC (nothing connected)")
	s.one("testPress", "remote", "den")
	s.sees("remote", "the question", func(l looked) bool { return slices.Contains(l.Buttons, "Switch to den") })
	s.one("testPress", "remote", "Switch to den")
	with("none of the other TV's inputs")
	s.quit()
}
