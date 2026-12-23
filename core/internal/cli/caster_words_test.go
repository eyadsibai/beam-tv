package cli

import (
	"bytes"
	"context"
	"os"
	"testing"
)

// An empty entry in PATH (/usr/bin::/bin) is the current folder, as the shell has it: a cast
// there that can't be run is "Permission denied" (126), and none at all "command not found"
// (127).
func TestForegroundCommandWithAnEmptyPATHEntry(t *testing.T) {
	sandbox(t, "")
	t.Chdir(t.TempDir())
	t.Setenv("PATH", t.TempDir()+"::"+t.TempDir())
	run := func() (int, string) {
		var errs bytes.Buffer
		b := &beam{stdout: &bytes.Buffer{}, stderr: &errs}
		return b.foregroundCommand(context.Background(), "cast", "pause"), errs.String()
	}
	if code, errs := run(); code != 127 || errs != "rimokon: cast: command not found\n" {
		t.Errorf("none: exit %d, %q", code, errs)
	}
	if err := os.WriteFile("cast", []byte("#!/bin/sh\nexit 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, errs := run(); code != 126 || errs != "rimokon: cast: Permission denied\n" {
		t.Errorf("one that can't be run: exit %d, %q", code, errs)
	}
}
