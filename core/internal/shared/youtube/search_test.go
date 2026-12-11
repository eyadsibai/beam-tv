package youtube

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsLink(t *testing.T) {
	for s, want := range map[string]bool{
		"https://youtu.be/x": true, "  HTTP://example.com/a?b=c \n": true, "http://x": true,
		"https://": false, "cats https://youtu.be/x": false, "https://a b": false, "ftp://x": false, "rain": false,
	} {
		if IsLink(s) != want {
			t.Errorf("IsLink(%q) = %v", s, !want)
		}
	}
}

// TestSearchErrorsKeepTheSearchOut: yt-dlp's last line, without the search or any link.
func TestSearchErrorsKeepTheSearchOut(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf 'ERROR: query \"rain s3cret\" via https://www.youtube.com/r?q=s3cret\\n' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "yt-dlp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var out strings.Builder
	err := Search("  rain   s3cret ", 15, &out)
	if err == nil || err.Error() != `ERROR: query "the search" via the link` || out.Len() != 0 {
		t.Errorf("%v %q", err, out.String())
	}
	if err := Search("https://youtu.be/x?s3cret", 15, &out); err != ErrLink {
		t.Errorf("a link: %v", err)
	}
}
