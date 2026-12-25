package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// What `status --json` says that each kind of TV can do. The phone's page and the Linux app and widget
// show their controls by it, and not by the brand (#863): their tests read the same file, so a field
// with another name fails there. RIMOKON_GOLDEN=write records it again.
func TestWhatStatusSaysEachKindCanDo(t *testing.T) {
	invented := screenTestDriver("invented", func(c device.Config) device.Driver { return invented{c} })
	var lines []string
	for _, kind := range append(slices.DeleteFunc(slices.Clone(recordedKinds), func(k string) bool { return k == "unknown" }), invented) {
		setupBox(t, "default = 'box'\n[tv.box]\nkind = '"+kind+"'\nhost = '127.0.0.9'\n")
		_, out, errs, _ := runBeam(t, "status", "--json")
		var said struct {
			TV  map[string]any   `json:"tv"`
			TVs []map[string]any `json:"tvs"`
		}
		if err := json.Unmarshal([]byte(out), &said); err != nil || len(said.TVs) != 1 {
			t.Fatalf("%s: %q %q", kind, out, errs)
		}
		if said.TV["backend"] != kind || said.TVs[0]["kind"] != kind {
			t.Errorf("%s: the fields for its kind have changed: %v, %v", kind, said.TV["backend"], said.TVs[0]["kind"])
		}
		can := func(all map[string]any, keep string) map[string]any {
			some := map[string]any{keep: all[keep]}
			for name, v := range all {
				if strings.HasPrefix(name, "can_") || name == "kind_name" {
					some[name] = v
				}
			}
			return some
		}
		line, err := json.Marshal(map[string]any{"tv": can(said.TV, "backend"), "row": can(said.TVs[0], "kind")})
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, strings.ReplaceAll(string(line), invented, "invented"))
	}
	path, got := filepath.Join("testdata", "kinds", "abilities.jsonl"), strings.Join(lines, "\n")+"\n"
	if os.Getenv("RIMOKON_GOLDEN") == "write" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	recorded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(recorded) != got {
		t.Error(fmt.Sprintf("%s has\n%s\nnow it's\n%s", path, recorded, got))
	}
}
