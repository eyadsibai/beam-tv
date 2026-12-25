package caster

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The computer's sound goes through the first ffmpeg on the PATH that can take it in: Rimokon's Nix
// package puts its own first, which can't.
func TestTheFFmpegThatTakesInThisComputersSound(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("refused on a Mac")
	}
	dir := t.TempDir()
	bin := func(name string) string { return filepath.Join(dir, name) }
	for name, does := range map[string]string{"plain": "echo \"Unknown format 'pulse'.\"", "full": "echo 'Demuxer pulse [Pulse audio input]:'", "broken": "exit 1"} {
		if err := os.Mkdir(bin(name), 0o700); err != nil {
			t.Fatal(err)
		}
		script(t, bin(name), "ffmpeg", does)
	}
	for _, c := range []struct{ path, want string }{
		{bin("plain") + ":" + bin("broken") + ":" + bin("none") + ":" + bin("full"), bin("full/ffmpeg")},
		{bin("full") + ":" + bin("plain"), bin("full/ffmpeg")},
		{bin("plain"), ""}, {bin("none"), ""},
	} {
		t.Setenv("PATH", c.path)
		got, err := soundTaker(t.Context())
		if got != c.want || (err != nil) != (c.want == "") {
			t.Errorf("PATH=%s: %q, %v", c.path, got, err)
		}
	}
}

// The Linux window's file chooser offers all that a folder gives the queue.
func TestTheFileChooserOffersWhatCastPlays(t *testing.T) {
	qml, err := os.ReadFile("../../../apps/linux/Service.qml")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`(?s)mediaPatterns: \[(.*?)\]`).FindSubmatch(qml)
	if list == nil || !strings.Contains(string(qml), `" | " + root.mediaPatterns`) {
		t.Fatal("the file chooser has no patterns")
	}
	for _, ext := range slices.Concat(videoExts, audioExts) {
		if !strings.Contains(string(list[1]), `"`+strings.TrimPrefix(ext, ".")+`"`) {
			t.Errorf("it doesn't offer %s", ext)
		}
	}
}
