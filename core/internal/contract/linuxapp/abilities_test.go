//go:build linux

package linuxapp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/kindtable"
)

// What the two windows show for each kind of TV, by what `status --json` says it can do (#863), and as
// they did when they went by its brand: testdata/kinds.txt was recorded then. An older Rimokon says
// only the brand, and gets the same windows. RIMOKON_GOLDEN=write records it again.
func TestTheWindowsShowWhatEachKindOfTVCanDo(t *testing.T) {
	needQuickshell(t) // or each kind is skipped, and the record is empty
	type object = map[string]any
	kinds := []string{"lg", "samsung", "androidtv", "roku", "chromecast", "dlna", "cec"}
	table, older := kindtable.New(kinds...), kindtable.New(kinds...)
	for _, line := range strings.Split(strings.TrimSpace(readSource(t, "core", "internal", "cli", "testdata", "kinds", "abilities.jsonl")), "\n") {
		var says struct{ TV, Row object }
		if err := json.Unmarshal([]byte(line), &says); err != nil {
			t.Fatal(err)
		}
		kind := says.TV["backend"].(string)
		for _, version := range []string{"this", "an older"} {
			t.Run(kind+" with "+version+" Rimokon", func(t *testing.T) {
				tv := object{"id": "living_room", "reachable": true, "on": true, "volume": nil}
				row := object{"host": "127.250.250.250"}
				for name, v := range says.TV {
					if version == "this" || name == "backend" || kind == "roku" { // no older one knew a Roku
						tv[name] = v
					}
				}
				for name, v := range says.Row {
					if version == "this" || name == "kind" || kind == "roku" {
						row[name] = v
					}
				}
				named := func(id string) object {
					o := object{"id": id}
					for name, v := range row {
						o[name] = v
					}
					return o
				}
				status, err := json.Marshal(object{"tv": tv, "speaker": object{}, "screen": object{}, "setup": object{"configured": true}, "scenes": []any{},
					"tvs": []object{named("living_room"), named("den")}})
				if err != nil {
					t.Fatal(err)
				}
				s := controlsOn(t, string(status))
				look := func(surface string) string {
					l := s.sees(surface, "itself", func(l looked) bool { return len(l.Texts) > 4 })
					return fmt.Sprintf("%d boxes, %d sliders, %d switches, %d keys\nsays %q\nbuttons %q", l.Boxes, len(l.Bars), l.Switches, len(l.Keys), l.Texts, l.Buttons)
				}
				to := table
				if version != "this" {
					to = older
				}
				s.sees("remote", "its TV", func(l looked) bool { return strings.Contains(fmt.Sprint(l.Texts), "living room") })
				for _, surface := range []string{"remote", "cast"} {
					shown := look(surface)
					if kind == "invented" { // as one that takes only a cast, and no YouTube app
						continue
					}
					to.Add(kind, kind, surface, shown)
				}
				for _, surface := range []string{"remote", "cast"} {
					for _, typed := range [][2]string{{"words typed", "cats"}, {"a link to a video", "https://youtu.be/dQw4w9WgXcQ"}} {
						what, words := typed[0], typed[1]
						if _, err := s.ipc("testFill", surface, words); err != nil {
							t.Fatal(err)
						}
						if shown := look(surface); kind != "invented" {
							to.Add(kind, kind, surface+", with "+what, shown)
						}
					}
					if _, err := s.ipc("testFill", surface, "https://youtu.be/dQw4w9WgXcQ"); err != nil {
						t.Fatal(err)
					}
					shown := look(surface)
					if app := strings.Contains(shown, appWords(t, "en")["cast.link.youtubeHint"].(string)); kind == "invented" && surface == "cast" && app != (version != "this") {
						t.Errorf("a kind that no window knows: its YouTube app is offered: %t, by %s", app, shown)
					}
				}
				s.quit()
			})
		}
	}
	path := contract.Repo("core", "internal", "contract", "linuxapp", filepath.Join("testdata", "kinds.txt"))
	table.Hold(t, path)
	older.Hold(t, path)
}
