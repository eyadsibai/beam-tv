package message

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// The film is 120 frames of one picture. Reading and converting it for each took three times the
// computing: seconds on a slow computer, with the message not on the TV yet.
func TestMovieReadsItsPictureOnce(t *testing.T) {
	requireAss(t)
	ffmpeg, err := FFmpeg(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	report := filepath.Join(dir, "report")
	// Movie takes FFREPORT away, so it's put back here: what FFmpeg did, counted, at level 40
	stub := "#!/bin/sh\nFFREPORT=" + textfmt.ShellQuote("file="+report+":level=40") + " exec " + textfmt.ShellQuote(ffmpeg) + ` "$@"` + "\n"
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := Movie(t.Context(), dir, Options{Text: "Dinner"}); err != nil {
		t.Fatal(err)
	}
	said, err := os.ReadFile(report) // the film's: it's the last that ran
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"; 1 frames decoded", " 120 frames encoded"} {
		if !strings.Contains(string(said), want) {
			t.Errorf("no %q in what FFmpeg says it did:\n%s", want, said)
		}
	}
}
