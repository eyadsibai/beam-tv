package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

func TestCasterUsesOneSettingsSnapshot(t *testing.T) {
	sandbox(t, "")
	t.Setenv("BEAM_TV_KIND", "")
	t.Setenv("BEAM_TV_HOST", "")
	t.Setenv("BEAM_TV_box", "")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "cast"), []byte("#!/bin/sh\nprintf '%s %s\\n' \"$BEAM_TV_HOST\" \"$CAST_HOST\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := config.ConfigFile()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// Replace the path while the first read still has the original file open.
	replacement := path + ".next"
	if err := os.WriteFile(replacement, []byte("BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.8'\nCAST_HOST=127.0.0.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			done <- err
			return
		}
		defer f.Close()
		if err := os.Rename(replacement, path); err != nil {
			done <- err
			return
		}
		_, err = fmt.Fprint(f, "BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'\nCAST_HOST=127.0.0.6\n")
		done <- err
	}()
	var out, errs bytes.Buffer
	b := &beam{stdout: &out, stderr: &errs}
	code := b.run(context.Background(), []string{"cast", "pause"})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if code != 0 || out.String() != "127.0.0.9 127.0.0.6\n" || errs.Len() != 0 {
		t.Errorf("cast: exit %d, stdout %q, stderr %q", code, out.String(), errs.String())
	}
}
