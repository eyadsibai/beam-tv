//go:build linux || darwin

package caster

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

// TestMediaRealYtDlpLink: the real yt-dlp takes the arguments Beam gives it, and Beam reads
// what it really answers. The link is a file on a loopback site of the test's own, which
// yt-dlp's generic extractor reads as it is: nothing leaves this computer.
func TestMediaRealYtDlpLink(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	path, err := exec.LookPath("yt-dlp")
	contract.Need(t, err == nil, fmt.Sprintf("no yt-dlp here: %v", err))
	// Its interpreter's folder too, when there is one on PATH: its first line may look for it
	// there (Nix's yt-dlp names its own)
	interpreter := ""
	if python, err := exec.LookPath("python3"); err == nil {
		interpreter = ":" + py.ShellQuote(filepath.Dir(python))
	}
	film := f.makeMedia(dir, "a.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart")
	site := newMediaSite(t, map[string]mediaPage{"/a.mp4": {kind: "video/mp4", data: mediaFileBytes(t, film)}})
	// Its arguments, as Beam gave them, beside the real one's run. The site is loopback, past
	// the home's dead proxy; yt-dlp's cache is the scratch home's.
	f.Stub("yt-dlp", `printf '%s\n' "$*" >>"$HOME/yt-dlp-args"
PATH="$PATH"`+interpreter+` NO_PROXY=127.0.0.1 no_proxy=127.0.0.1 exec `+py.ShellQuote(path)+` "$@"`)
	f.ok("play", site.URL+"/a.mp4")
	st := f.untilFor(120*time.Second, object{"state": func(v any) bool { return v == "playing" || v == "error" }})
	mediaEqual(t, []any{st["state"], st["message"], st["mode"], st["title"]}, []any{"playing", "", "stream", "a"})
	code, _, b := f.get(f.mediaPath())
	mediaEqual(t, code, 200)
	mediaEqual(t, f.servedKind(b)[0], "matroska,webm")
	// One run, with the link on stdin, never on its command line
	args := strings.TrimSpace(f.read("yt-dlp-args"))
	if strings.Count(args, "\n") != 0 || !strings.HasPrefix(args, "-j --no-playlist --no-warnings -f ") ||
		!strings.HasSuffix(args, " --batch-file -") || strings.Contains(args, site.URL) {
		t.Errorf("yt-dlp was run with %q", args)
	}
	if strings.Contains(f.daemonLog(), "couldn't be played") {
		t.Error(f.daemonLog())
	}
}
