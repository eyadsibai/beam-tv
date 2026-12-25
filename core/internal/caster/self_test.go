package caster

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestBeamCommandRunsThisProgramWhileItsFileIsThere(t *testing.T) {
	dir := t.TempDir()
	onPath, own, other := filepath.Join(dir, "beam"), filepath.Join(dir, "own"), filepath.Join(dir, "stand-in")
	for _, p := range []string{onPath, own} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	was := Self
	t.Cleanup(func() { Self = was })
	for _, c := range []struct{ what, self, env, want string }{
		{"its own file", own, "", own},
		{"its file gone in an upgrade", filepath.Join(dir, "gone"), "", onPath},
		{"no file known", "", "", onPath},
		{"the tests' stand-in", own, other, other},
	} {
		Self = c.self
		t.Setenv("BEAM_SELF", c.env)
		cmd := beamCommand(context.Background(), "tv", "host")
		if cmd.Path != c.want || cmd.Args[0] != "beam" || len(cmd.Args) != 3 {
			t.Errorf("%s: runs %s as %q, want %s as rimokon tv host", c.what, cmd.Path, cmd.Args, c.want)
		}
	}
}
