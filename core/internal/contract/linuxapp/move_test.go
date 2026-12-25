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
)

// The remote moves what's on its TV to another one: which TVs there are, that this one goes on
// meanwhile, and all that the move said, which is more than the header has room for.
func TestRemoteMovesToAnotherTV(t *testing.T) {
	s := &controls{newSmoke(t), map[string]int{}}
	s.copyApp()
	s.withLook()
	var status map[string]any
	if err := json.Unmarshal([]byte(fakeStatus), &status); err != nil {
		t.Fatal(err)
	}
	set := func(tvs ...string) {
		t.Helper()
		rows := []any{}
		for _, name := range tvs {
			rows = append(rows, map[string]any{"id": name, "kind": "lg"})
		}
		status["tvs"] = rows
		text, err := json.Marshal(status)
		if err != nil {
			t.Fatal(err)
		}
		s.write("new", string(text), 0600)
		if err := os.Rename(filepath.Join(s.home, "new"), filepath.Join(s.home, "status-living_room.json")); err != nil {
			t.Fatal(err)
		}
	}
	const move = "Go on watching on another TV"
	set("living_room")
	s.start("remote")
	s.waitFor("connection", func(state appState) bool { return state.Connected })
	s.sees("remote", "no move with one TV", func(l looked) bool { return slices.Contains(l.Buttons, "Netflix") && !slices.Contains(l.Tips, move) })

	set("living_room", "den", "guest_room")
	s.call("testAsk")
	before := s.sees("remote", "the move's button alone", func(l looked) bool {
		return slices.Contains(l.Tips, move) && !slices.Contains(l.Buttons, "Move to den")
	})
	s.one("testPress", "remote", move)
	choices := s.sees("remote", "the other TVs", func(l looked) bool {
		return slices.Contains(l.Buttons, "Move to den") && slices.Contains(l.Buttons, "Move to guest room") && !slices.Contains(l.Buttons, "Move to living room")
	})
	s.write("hold-move", "", 0600)
	s.one("testPress", "remote", "Move to guest room")
	going := s.sees("remote", "the move going on", func(l looked) bool {
		return l.text("Moving to guest room…") && l.text("living room goes on until it plays there") && !slices.Contains(l.Buttons, "Move to den")
	})
	for what, now := range map[string]looked{"the other TVs": choices, "the move going on": going} {
		if !reflect.DeepEqual(now.Keys, before.Keys) {
			t.Errorf("%s: the keys moved from\n%v to\n%v", what, before.Keys, now.Keys)
		}
	}
	requireCalls(t, s.smoke, "beam -t =living_room move =guest_room")
	if err := os.Remove(filepath.Join(s.home, "hold-move")); err != nil {
		t.Fatal(err)
	}
	s.sees("remote", "how it went", func(l looked) bool {
		return l.text("Netflix is open there. living_room is paused.") && !strings.Contains(strings.Join(l.Texts, "\n"), "goes on until")
	})
	s.write("refuse-move", "", 0600)
	s.one("testPress", "remote", move)
	s.one("testPress", "remote", "Move to den")
	s.sees("remote", "why it wasn't moved", func(l looked) bool { return l.text("living_room shows HDMI 1, which can't be moved") })
	s.quit()
}
