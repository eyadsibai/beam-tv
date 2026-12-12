package apps

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// TestMain gives the tests a scratch home: tvapps.py imports tvcommon, which must never
// see the real settings.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "beam-apps-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"BEAM_TV": "", "BEAM_NO_DISCOVERY": "1"} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// probes are names to find and normalise: every name and ID in the catalog, and some
// that test the edges.
func probes() []string {
	p := []string{"", " ", "netflix", "NETFLIX", "prime  video", "Disney Plus", "disney+", "hbo-max", "Straße",
		"STRASSE", "ΣΊΣΥΦΟΣ", "İstanbul", "ſ", "Ⅻ", "١٢٣", "Apple TV+", "apple tv", "nope", "com.netflix.ninja",
		"3201907018807", "11101200001", "org.tizen.browser", "Internet (browser)", "YouTube Music", "youtube"}
	for _, a := range Catalog {
		p = append(append(append(p, a.Names()...), a.LG...), a.Samsung...)
		if a.AndroidTV != "" {
			p = append(p, a.AndroidTV)
		}
	}
	return p
}

// dump is the catalog, Known for each kind, and Find and Norm on the probes, as JSON:
// the same shape the Python side prints.
type dump struct {
	Catalog []map[string]any    `json:"catalog"`
	Known   map[string][]string `json:"known"` // kind: "label=id,id" in order
	Find    []any               `json:"find"`  // the label found, or null
	Norm    []string            `json:"norm"`
}

func goDump(probes []string) dump {
	d := dump{Known: map[string][]string{}}
	for _, a := range Catalog {
		d.Catalog = append(d.Catalog, map[string]any{"label": a.Label, "aliases": nonNil(a.Aliases), "lg": nonNil(a.LG),
			"samsung": nonNil(a.Samsung), "androidtv": a.AndroidTV, "icon": a.Icon})
	}
	for _, kind := range []string{"lg", "samsung", "androidtv"} {
		d.Known[kind] = []string{}
		for _, a := range Known(kind) {
			d.Known[kind] = append(d.Known[kind], fmt.Sprint(a.Label, "=", a.IDs(kind)))
		}
	}
	for _, p := range probes {
		if a := Find(p); a != nil {
			d.Find = append(d.Find, a.Label)
		} else {
			d.Find = append(d.Find, nil)
		}
		d.Norm = append(d.Norm, Norm(p))
	}
	return d
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

const pyDump = `import json, sys
sys.dont_write_bytecode = True
sys.path.insert(0, sys.argv[1])
import tvapps
probes = json.loads(sys.argv[2])
known = {}
for kind in ("lg", "samsung", "androidtv"):
    known[kind] = []
    for label, ids in tvapps.known(kind).items():
        ids = ids if isinstance(ids, tuple) else (ids,)
        known[kind].append(label + "=[" + " ".join(ids) + "]")
print(json.dumps({
    "catalog": [{"label": a.label, "aliases": list(a.aliases), "lg": list(a.lg), "samsung": list(a.samsung),
                 "androidtv": a.androidtv, "icon": a.icon} for a in tvapps.CATALOG],
    "known": known,
    "find": [(a.label if (a := tvapps.find(p)) else None) for p in probes],
    "norm": [tvapps.norm(p) for p in probes],
}))
`

// The Go catalog is tvapps.py's, app for app and ID for ID, and finds and normalises
// names as it does.
func TestSameAsTvapps(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("BEAM_CONTRACT_STRICT") != "" {
			t.Fatal("python3 isn't here to compare with tvapps.py")
		}
		t.Skip("python3 isn't here to compare with tvapps.py")
	}
	share, err := filepath.Abs(filepath.Join("..", "..", "..", "..", ".local", "share", "beam"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(share, "tvapps.py")); err != nil {
		t.Skip("tvapps.py isn't beside this source (core/ alone)")
	}
	p := probes()
	in, _ := json.Marshal(p)
	out, err := exec.Command(py, "-I", "-c", pyDump, share, string(in)).Output()
	if err != nil {
		t.Fatalf("tvapps.py: %v", err)
	}
	var want, got dump
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(goDump(p))
	json.Unmarshal(b, &got) // through JSON both, so the types compare
	if !reflect.DeepEqual(got.Catalog, want.Catalog) {
		for i := range max(len(got.Catalog), len(want.Catalog)) {
			var g, w any
			if i < len(got.Catalog) {
				g = got.Catalog[i]
			}
			if i < len(want.Catalog) {
				w = want.Catalog[i]
			}
			if !reflect.DeepEqual(g, w) {
				t.Errorf("app %d: Go %v, tvapps.py %v", i, g, w)
			}
		}
	}
	if !reflect.DeepEqual(got.Known, want.Known) {
		t.Errorf("Known: Go %v, tvapps.py %v", got.Known, want.Known)
	}
	for i, q := range p {
		if !reflect.DeepEqual(got.Find[i], want.Find[i]) {
			t.Errorf("Find(%q): Go %v, tvapps.py %v", q, got.Find[i], want.Find[i])
		}
		if got.Norm[i] != want.Norm[i] {
			t.Errorf("Norm(%q): Go %q, tvapps.py %q", q, got.Norm[i], want.Norm[i])
		}
	}
}

func TestFind(t *testing.T) {
	for name, want := range map[string]string{"amazon prime": "Prime Video", "3201512006785": "Prime Video",
		"Disney  Plus": "Disney+", "org.tizen.browser": "Internet", "com.dazn": "DAZN"} {
		if a := Find(name); a == nil || a.Label != want {
			t.Errorf("Find(%q) = %v, want %s", name, a, want)
		}
	}
	if a := Find("--"); a != nil {
		t.Errorf("Find of nothing to match: %v", a.Label)
	}
	if ids := Find("YouTube").IDs("samsung"); !reflect.DeepEqual(ids, []string{"111299001912"}) {
		t.Errorf("YouTube's Samsung ID: %v", ids)
	}
}
