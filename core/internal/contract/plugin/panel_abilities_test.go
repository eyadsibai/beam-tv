//go:build linux || darwin

package plugin

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/kindtable"
)

// What the bar's panel shows for each kind of TV, by what `status --json` says it can do (#863), and
// as it did when it went by its brand: testdata/panel-kinds.txt was recorded then. An older Rimokon
// says only the brand, and gets the same panel. RIMOKON_GOLDEN=write records it again.
func TestPanel_ShowsWhatEachKindOfTVCanDo(t *testing.T) {
	omarchyShell(t)
	type object = map[string]any
	kinds := []string{"lg", "samsung", "androidtv", "roku", "chromecast", "dlna", "cec"}
	table, older := kindtable.New(kinds...), kindtable.New(kinds...)
	lines := read(t, contract.Repo("core", "internal", "cli", "testdata", "kinds", "abilities.jsonl"))
	for _, line := range strings.Split(strings.TrimSpace(lines), "\n") {
		var says struct{ TV object }
		if err := json.Unmarshal([]byte(line), &says); err != nil {
			t.Fatal(err)
		}
		kind := says.TV["backend"].(string)
		if kind == "invented" { // one that takes only a cast has the same panel as DLNA's
			says.TV["backend"], kind = "invented", "dlna"
		}
		for version, to := range map[string]*kindtable.Table{"this": table, "an older": older} {
			t.Run(says.TV["backend"].(string)+" with "+version+" Rimokon", func(t *testing.T) {
				tv := object{"id": "living_room", "reachable": true, "on": true, "volume": nil}
				for name, v := range says.TV {
					if version == "this" || name == "backend" || kind == "roku" { // no older one knew a Roku
						tv[name] = v
					}
				}
				status, err := json.Marshal(object{"tv": tv, "speaker": object{}, "screen": object{}, "setup": object{"configured": true}, "scenes": []any{},
					"tvs": []object{{"id": "living_room", "kind": tv["backend"], "current": true}}})
				if err != nil {
					t.Fatal(err)
				}
				looks, _ := usePanel(t, map[string]string{"": string(status)}, nil, "Remote (Enter)")
				l := looks[0]
				to.Add(kind, kind, "panel", fmt.Sprintf("%d switches\nsays %q\nbuttons %q", l.Switches, l.Texts, l.Buttons))
			})
		}
	}
	path := contract.Repo("core", "internal", "contract", "plugin", "testdata", "panel-kinds.txt")
	table.Hold(t, path)
	older.Hold(t, path)
}
