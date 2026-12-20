package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
)

func TestPanicIsLoggedWithoutPrivateValues(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	tools["panic-fixture"] = func([]string) int { panic("private movie title failed at /private/film.mp4 token=secret123") }
	defer delete(tools, "panic-fixture")
	// The test must report a regression instead of aborting the entire test binary.
	defer func() {
		if recover() != nil {
			t.Error("top-level panic escaped")
		}
	}()
	if got := run([]string{"beam-core", "panic-fixture"}); got != 1 {
		t.Errorf("panic exit = %d", got)
	}
	data, err := os.ReadFile(beamlog.Path())
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); !strings.Contains(s, "ERROR") || !strings.Contains(s, "panic") || !strings.Contains(s, "TestPanicIsLoggedWithoutPrivateValues") || strings.Contains(s, "film.mp4") || strings.Contains(s, "secret123") || strings.Contains(s, "private movie title") {
		t.Errorf("panic log = %q", s)
	}
}
