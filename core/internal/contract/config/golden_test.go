//go:build linux || darwin

package config

import (
	"encoding/json"
	"flag"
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
	file string
	mu   sync.Mutex
	want map[string]outcome
	got  map[string]outcome
}

func loadGolden(t *testing.T) *golden {
	t.Helper()
	g := &golden{file: filepath.Join("testdata", t.Name()+".json"), got: map[string]outcome{}}
	if *update {
		if contract.InGo() {
			t.Fatal("-update writes what the bash beam does: run it with BEAM_IMPL=python")
		}
		t.Cleanup(func() { // after the parallel cases
			b, err := json.MarshalIndent(g.got, "", "  ")
			if err == nil {
				err = os.MkdirAll("testdata", 0o755)
			}
			if err == nil {
				err = os.WriteFile(g.file, append(b, '\n'), 0o644)
			}
			if err != nil {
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
		var missed []string
		for k := range g.want {
			if _, ok := g.got[k]; !ok {
				missed = append(missed, k)
			}
		}
		sort.Strings(missed)
		if len(missed) > 0 && !t.Failed() && !t.Skipped() {
			t.Errorf("%s has cases no test ran: %q", g.file, missed)
		}
	})
	return g
}

// check holds a run to what the bash beam did in the same case.
func (g *golden) check(t *testing.T, key string, got outcome) {
	t.Helper()
	g.mu.Lock()
	g.got[key] = got
	want, ok := g.want[key]
	g.mu.Unlock()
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
		b, err := os.ReadFile(h.Path(name))
		if err != nil {
			return nil
		}
		s := tidy(string(b))
		return &s
	}
	return outcome{Code: r.Code, Out: tidy(r.Out), Err: tidy(r.Err), Config: file(configFile), Learned: file(learnedFile)}
}
