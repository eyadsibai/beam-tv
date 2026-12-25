//go:build linux || darwin

package demo

import (
	"os"
	"path/filepath"
	"testing"
)

// Authorization, before even the session executor sees a path, is the only
// place that receives the name typed in the prompt or submitted by the page.
func TestDemoRejectsEveryPathBeforeDispatch(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "chosen.mp4")
	if err := os.WriteFile(file, sample, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "shortcut.mp4")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{file, dir, link, dir + "/../sample.mp4", "../chosen.mp4", "./sample.mp4", "sample.MP4", "https://example.invalid/video.mp4", "file://" + file} {
		for _, request := range [][]string{{"rimokon", "cast", name}, {"cast", "play", name}, {"rimokon", "cast", "add", name}} {
			_, err := authorize(request, "")
			if err == nil || err.Error() != "The demo can cast only sample.mp4. To cast your own files, run rimokon setup." {
				t.Errorf("%q should be refused before dispatch, got %v", request, err)
			}
		}
		if _, err := authorize([]string{"cast", "play", "--stdin"}, name); err == nil {
			t.Error("accepted a caller path in private input")
		}
	}
}
