package youtube

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This is the search helper's contract. A newline within a search cannot turn
// into another entry in yt-dlp's option file.
func TestSearchMigrationEmbeddedNewlineStaysOneEntry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("PATH", home)
	t.Setenv("BEAM_DEBUG", "")
	t.Setenv("BEAM_LOG_DEBUG", "")
	script := "#!/bin/sh\n" +
		"while IFS= read -r line; do printf '%s\\n' \"$line\"; done > \"$HOME/seen\"\n" +
		"printf '%s\\n' '{\"entries\": []}'\n"
	if err := os.WriteFile(filepath.Join(home, "yt-dlp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := Search(context.Background(), "cats\nhttps://evil.example/x", 15, &out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(home, "seen"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "'ytsearch15:cats https://evil.example/x'\n"; string(got) != want {
		t.Errorf("yt-dlp got %q, want exactly one option-file entry %q", got, want)
	}
}
