package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A sleep timer runs this program again as beam: beam itself, whatever link it was run by,
// or beam-core with beam before beam's arguments (never beam beam, which is no command).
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
	for exe, want := range map[string][]string{
		beam:                           {beam},
		filepath.Join(dir, "old-core"): {beam},
		filepath.Join(dir, "dlna"):     {beam},
		core:                           {core, "beam"},
	} {
		if got := self(exe); !slices.Equal(got, want) {
			t.Errorf("self(%s) = %q, want %q", exe, got, want)
		}
	}
}
