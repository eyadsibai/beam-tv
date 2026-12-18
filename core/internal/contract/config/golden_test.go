//go:build linux || darwin

package config

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// update writes testdata/<test>.json from what the bash beam does: the beam the Go beam's
// settings commands were measured against while both changed the same files (BEAM_IMPL=python).
var update = flag.Bool("update", false, "write testdata/*.json from the bash beam's runs (with BEAM_IMPL=python)")

// outcome is a run and the files it leaves, the home's folder written as ~.
type outcome struct {
	Code    int
	Out     string
	Err     string
	Config  *string `json:",omitempty"`
	Learned *string `json:",omitempty"`
}

// golden is what the bash beam did, by case, kept in testdata/<test>.json.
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
	if *update {
		if contract.InGo() {
			t.Fatal("-update writes what the bash beam does: run it with BEAM_IMPL=python")
		}
		t.Cleanup(func() { // after the parallel cases
			if t.Failed() || t.Skipped() {
				return
			}
			if err := g.write(); err != nil {
				t.Error(err)
			}
		})
		return g
	}
	b, err := os.ReadFile(g.file)
	if err != nil {
		t.Fatalf("%v (go test -run '%s$' -update, with BEAM_IMPL=python, writes it)", err, t.Name())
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

// write replaces the fixture only with a complete set of successful outcomes.
func (g *golden) write() error {
	if missed := g.missing(g.declared); len(missed) != 0 {
		return fmt.Errorf("%s: -update requires every declared case, missing %q", g.file, missed)
	}
	if len(g.got) != len(g.declared) {
		return fmt.Errorf("%s: -update recorded undeclared cases", g.file)
	}
	b, err := json.MarshalIndent(g.got, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(g.file)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".golden-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = f.Chmod(0o644)
	if err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), g.file)
}

// check holds a run to what the bash beam did in the same case.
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
	if *update {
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
	configFile  = "config/beam/config"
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

func TestGoldenPartialUpdatePreservesFixture(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.json")
	const before = "original fixture\n"
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	g := &golden{file: path, declared: map[string]bool{"a": true, "b": true},
		got: map[string]outcome{"a": {Code: 1}}}
	if err := g.write(); err == nil {
		t.Fatal("partial update succeeded")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != before {
		t.Fatalf("partial update changed fixture: %q, %v", data, err)
	}
	g.got["b"] = outcome{Out: "complete"}
	if err := g.write(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]outcome
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !same(got["a"], g.got["a"]) || !same(got["b"], g.got["b"]) {
		t.Errorf("complete fixture: %s", data)
	}
}
