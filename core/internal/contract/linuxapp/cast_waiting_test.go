//go:build linux

package linuxapp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// A queue that only waits, paused, has no TV yet, and the caster refuses a jump: neither window offers one
// then. Play and stop stay, and next where there's another video. An older service, which doesn't say that
// it waits, gets what it did (#819). Nor is there a jump in a live stream (#279).
func TestAQueueThatWaitsIsOfferedNoJump(t *testing.T) {
	s := newSmoke(t)
	s.copyApp()
	// cast watch says each state as the test writes it, a file each
	s.write("bin/cast", strings.Replace(fakeCast, `  watch) echo '{"state":"idle","queue":[],"index":-1,"position":0,"duration":0}'; exec sleep 600 ;;`,
		`  watch) n=0; while :; do if [ -e "$HOME/said-$n" ]; then cat "$HOME/said-$n"; n=$((n+1)); else sleep 0.05; fi; done ;;`, 1), 0755)
	probe := func(file, needle, code string) {
		t.Helper()
		path := filepath.Join(s.app, file)
		b, err := os.ReadFile(path)
		if err != nil || strings.Count(string(b), needle) != 1 {
			t.Fatalf("%s: %v, or not one %q", file, err, needle)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(b), needle, code+needle, 1)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// What a window shows of a cast: its buttons, by their glyphs, and whether it has a seek bar
	probe("shell.qml", "    function state(): string {", `    function testOffers(surface: string): string {
      let win = surface === "cast" ? casterLoader.item : remoteLoader.item
      if (!win) return "{}"
      if (surface === "remote") win.tab = "cast"
      let found = { title: String((surface === "cast" ? win.cs : media.cs).title || ""), bar: false, buttons: [] }
      let look = function(item) {
        if (!item.visible) return
        if (item.knobSize !== undefined && item.maximum === 600) found.bar = true
        if (item.iconText && item.enabled) found.buttons.push(item.iconText)
        for (let i = 0; i < item.children.length; i++) look(item.children[i])
      }
      look(win.contentItem)
      return JSON.stringify(found)
    }
    function testKey(back: bool): void { casterLoader.item.jump(back ? "-10" : "+10") }
`)
	const back, forward, play, next, stop = "󰴪", "󰵱", "󰐊", "󰒭", "󰓛"
	said := 0
	says := func(title, waiting string) {
		s.write(fmt.Sprintf("said-%d.new", said), fmt.Sprintf(`{"state":"paused"%s,"title":%q,"src":"/v/a.mp4","index":0,"position":0,"duration":600,`+
			`"queue":[{"title":"a","src":"/v/a.mp4"},{"title":"b","src":"/v/b.mp4"}]}`+"\n", waiting, title), 0600)
		if err := os.Rename(filepath.Join(s.home, fmt.Sprintf("said-%d.new", said)), filepath.Join(s.home, fmt.Sprintf("said-%d", said))); err != nil {
			t.Fatal(err)
		}
		said++
	}
	s.start("remote")
	s.waitFor("connection", func(state appState) bool { return state.Connected })
	s.call("open", "cast")
	s.waitFor("caster", func(state appState) bool { return slices.Contains(state.Windows, "cast") })
	type offers struct {
		Title   string
		Bar     bool
		Buttons []string
	}
	for _, c := range []struct {
		title, waiting string
		jumps          bool
	}{
		{"on a TV", `,"waiting":false`, true},
		{"only waits", `,"waiting":true`, false},
		{"a radio station", `,"waiting":false,"live":true`, false},
		{"an older service", "", true},
	} {
		says(c.title, c.waiting)
		for surface, all := range map[string][]string{"cast": {back, forward, play, next, stop}, "remote": {play, next, stop}} {
			want := map[string]bool{"bar": c.jumps}
			for _, b := range all {
				want[b] = c.jumps || b != back && b != forward
			}
			var got map[string]bool
			var last string
			for end := time.Now().Add(20 * time.Second); !reflect.DeepEqual(got, want) && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				var o offers
				var err error
				if last, err = s.ipc("testOffers", surface); err != nil || json.Unmarshal([]byte(last), &o) != nil || o.Title != c.title {
					continue
				}
				got = map[string]bool{"bar": o.Bar}
				for _, b := range all {
					got[b] = slices.Contains(o.Buttons, b)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s, the %s window: it offers %v, want %v; %s", c.title, surface, got, want, last)
			}
		}
		// The keys do what the buttons do
		before := strings.Count(s.calls(), " cast seek +10\n")
		s.call("testKey", "false")
		if c.jumps {
			for end := time.Now().Add(20 * time.Second); strings.Count(s.calls(), " cast seek +10\n") == before; time.Sleep(50 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("%s: the key does nothing", c.title)
				}
			}
			continue
		}
		time.Sleep(time.Second)
		if strings.Count(s.calls(), " cast seek +10\n") != before {
			t.Errorf("%s: the key asked for a jump", c.title)
		}
	}
	s.quit()
}
