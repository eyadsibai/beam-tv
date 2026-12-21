//go:build linux || darwin

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// outcome is a run and the files it leaves, the home's folder written as ~.
type outcome struct {
	Code    int
	Out     string
	Err     string
	Config  *string `json:",omitempty"`
	Learned *string `json:",omitempty"`
}

// golden is the recorded contract by case in testdata/<test>.json, ported from the original pre-cutover behavioral snapshots to native TOML.
type golden struct {
	file     string
	mu       sync.Mutex
	want     map[string]outcome
	got      map[string]outcome
	declared map[string]bool
	selected map[string]bool
}

func loadGolden(t *testing.T) *golden {
	t.Helper()
	g := &golden{
		file: filepath.Join("testdata", t.Name()+".json"), got: map[string]outcome{},
		declared: map[string]bool{}, selected: map[string]bool{},
	}
	b, err := os.ReadFile(g.file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &g.want); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() || t.Skipped() {
			return
		}
		missed := g.missing(g.selected)
		if len(g.selected) == len(g.declared) { // a full run, so no fixture key may be obsolete
			for k := range g.want {
				if !g.declared[k] {
					missed = append(missed, k)
				}
			}
		}
		sort.Strings(missed)
		if len(missed) > 0 {
			t.Errorf("%s has cases no test ran: %q", g.file, missed)
		}
	})
	return g
}

// runCase declares every outcome before t.Run selects the subtest. The callback
// runs only for a selected case, regardless of the testing package's filters.
func (g *golden) runCase(t *testing.T, name string, commands [][]string, body func(*testing.T)) {
	t.Helper()
	keys := make([]string, 0, len(commands))
	g.mu.Lock()
	for _, args := range commands {
		key := name + ": " + strings.Join(args, " ")
		if g.declared[key] {
			t.Errorf("duplicate golden case %q", key)
		}
		g.declared[key] = true
		keys = append(keys, key)
	}
	g.mu.Unlock()
	t.Run(name, func(t *testing.T) {
		g.mu.Lock()
		for _, key := range keys {
			g.selected[key] = true
		}
		g.mu.Unlock()
		body(t)
	})
}

// missing returns the keys a selected or declared case didn't record.
func (g *golden) missing(keys map[string]bool) []string {
	var missed []string
	for key := range keys {
		if _, ok := g.got[key]; !ok {
			missed = append(missed, key)
		}
	}
	sort.Strings(missed)
	return missed
}

// check holds a run to the ported outcome in the same case.
func (g *golden) check(t *testing.T, key string, got outcome) {
	t.Helper()
	g.mu.Lock()
	g.got[key] = got
	selected := g.selected[key]
	want, ok := g.want[key]
	g.mu.Unlock()
	if !selected {
		t.Errorf("%s: undeclared golden case %q", g.file, key)
		return
	}
	if !ok {
		t.Errorf("%s has no case %q", g.file, key)
		return
	}
	if !same(got, want) {
		t.Errorf("%s:\n got %s\nwant %s", key, show(got), show(want))
	}
}

func same(a, b outcome) bool {
	eq := func(x, y *string) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }
	return a.Code == b.Code && a.Out == b.Out && a.Err == b.Err && eq(a.Config, b.Config) && eq(a.Learned, b.Learned)
}

func show(o outcome) string {
	b, _ := json.Marshal(o)
	return string(b)
}

const (
	configFile  = "config/beam/config.toml"
	learnedFile = "state/beam/learned"
)

// settle writes the config, and the learned file (none when nil).
func settle(t *testing.T, h *contract.Home, config string, learned *string) {
	t.Helper()
	for _, dir := range []string{"config/beam", "state/beam"} {
		if err := os.MkdirAll(h.Path(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.File(configFile, config, 0o600)
	if err := os.Remove(h.Path(learnedFile)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if learned != nil {
		h.File(learnedFile, *learned, 0o600)
	}
}

// run is beam <args> in h, and what it left.
func run(t *testing.T, h *contract.Home, args ...string) outcome {
	t.Helper()
	r := h.Beam(args...)
	dirs := []string{h.Dir}
	if real, err := filepath.EvalSymlinks(h.Dir); err == nil && real != h.Dir {
		dirs = append([]string{real}, dirs...)
	}
	tidy := func(s string) string {
		for _, d := range dirs {
			s = strings.ReplaceAll(s, d, "~")
		}
		return s
	}
	file := func(name string) *string {
		raw, err := readGoldenFile(h.Path(name))
		if err != nil {
			t.Fatal(err)
		}
		if raw == nil {
			return nil
		}
		s := tidy(*raw)
		return &s
	}
	return outcome{Code: r.Code, Out: tidy(r.Out), Err: tidy(r.Err), Config: file(configFile), Learned: file(learnedFile)}
}

// readGoldenFile treats only a missing file as absent; a snapshot read error
// must fail the golden case instead of being confused with a missing file.
func readGoldenFile(path string) (*string, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	text := string(b)
	return &text, nil
}

func TestGoldenSnapshotRead(t *testing.T) {
	dir := t.TempDir()
	missing, err := readGoldenFile(filepath.Join(dir, "missing"))
	if err != nil || missing != nil {
		t.Fatalf("missing file: %v, %v", missing, err)
	}
	if text, err := readGoldenFile(dir); err == nil || text != nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("directory: %v, %v; want a read error", text, err)
	}
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("settings\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	text, err := readGoldenFile(path)
	if err != nil || text == nil || *text != "settings\n" {
		t.Fatalf("snapshot: %v, %v", text, err)
	}
}
