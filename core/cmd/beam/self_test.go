package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A timer runs beam by the same stable path, even through a tool's link.
func TestSelf(t *testing.T) {
	dir := t.TempDir()
	beam := filepath.Join(dir, "beam")
	if err := os.WriteFile(beam, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	dlna := filepath.Join(dir, "dlna")
	if err := os.Symlink("beam", dlna); err != nil {
		t.Fatal(err)
	}
	// Homebrew upgrades remove the versioned Cellar folder, so keep bin/beam.
	cellar, bin := filepath.Join(dir, "Cellar", "beam-tv", "0.12.0", "bin"), filepath.Join(dir, "bin")
	for _, d := range []string{cellar, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cellar, "beam"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	brewBeam := filepath.Join(bin, "beam")
	if err := os.Symlink(filepath.Join(cellar, "beam"), brewBeam); err != nil {
		t.Fatal(err)
	}
	// Under the new name: rimokon is the program, and beam a link to it
	now := filepath.Join(dir, "now")
	rimokon, asBeam, asCast := filepath.Join(now, "rimokon"), filepath.Join(now, "beam"), filepath.Join(now, "cast")
	if err := errors.Join(os.Mkdir(now, 0o755), os.WriteFile(rimokon, nil, 0o755), os.Symlink("rimokon", asBeam), os.Symlink("rimokon", asCast)); err != nil {
		t.Fatal(err)
	}
	for exe, want := range map[string][]string{
		beam:                          {beam},
		dlna:                          {beam},
		brewBeam:                      {brewBeam},
		rimokon:                       {rimokon},
		asBeam:                        {asBeam},
		asCast:                        {rimokon},
		filepath.Join(dir, "unknown"): nil,
	} {
		if got := self(exe); !slices.Equal(got, want) {
			t.Errorf("self(%s) = %q, want %q", exe, got, want)
		}
	}
}
