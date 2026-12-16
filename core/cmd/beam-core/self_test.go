package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A sleep timer runs this program again as beam: beam itself, whatever link it was run by,
// or beam-core with beam before beam's arguments (never beam beam, which is no command).
// Run as beam or beam-core, it keeps the path it was started by, links and all.
func TestSelf(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"beam", "beam-core"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{"old-core": "beam", "dlna": "beam"} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	beam, core := filepath.Join(dir, "beam"), filepath.Join(dir, "beam-core")
	// Homebrew: bin/beam and bin/beam-core are links into a versioned Cellar folder that
	// brew upgrade removes, so a timer keeps the link it was started by, never the Cellar path
	cellar, bin := filepath.Join(dir, "Cellar", "beam-tv", "0.9.0", "bin"), filepath.Join(dir, "bin")
	for _, d := range []string{cellar, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"beam", "beam-core"} {
		if err := os.WriteFile(filepath.Join(cellar, name), nil, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(cellar, name), filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	brewBeam, brewCore := filepath.Join(bin, "beam"), filepath.Join(bin, "beam-core")
	for exe, want := range map[string][]string{
		beam:                           {beam},
		filepath.Join(dir, "old-core"): {beam},
		filepath.Join(dir, "dlna"):     {beam},
		core:                           {core, "beam"},
		brewBeam:                       {brewBeam},
		brewCore:                       {brewCore, "beam"},
	} {
		if got := self(exe); !slices.Equal(got, want) {
			t.Errorf("self(%s) = %q, want %q", exe, got, want)
		}
	}
}
