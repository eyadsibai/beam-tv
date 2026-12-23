//go:build linux || darwin

package lg

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const standaloneStdinLink = "https://example.com/watch?v=dQw4w9WgXcQ&token=s3cret-t0ken"

func TestDevMode_RenewsLGWhenCECTVIsCurrent(t *testing.T) {
	h := newTV(t).devmode()
	h.tvs("desk", tvSettings("desk", "cec", "auto"), tvSettings("living", "lg", h.host))
	h.File(screenDevTokenFile("living"), screenDevToken+"\n", 0o600)
	h.sim.Set(to{"devmode_token": screenDevToken})
	h.Beam("devmode", "renew").Want(0, screenDevRenewed, "")
	h.wantDevMode(1, 1)
}

func TestTVYouTubeVideoReadsTheOriginalLinkFromStdin(t *testing.T) {
	h := newTV(t)
	// Reaching the simulator's DIAL app proves the first line is a valid video;
	// with no screen ID, Beam never reaches YouTube's real lounge service.
	h.sim.Set(to{"dial_screens": false})
	h.with(noWOL, "LGTV_YT_DIAL=3").input(standaloneStdinLink+"\nnot a video\n").
		Beam("tv", "youtube", "--stdin").Want(1, "", "lgtv: the TV's YouTube app didn't give a screen id\n")
	h.baseWantDIALLog("POST")
	if got := h.read("state/beam/beam.log"); strings.Contains(got, "s3cret-t0ken") {
		t.Error("the input link's token was logged")
	}
}

// The old shell passed both the link and search on stdin to a separate TV tool.
// The public Go CLI now reads them itself. A pasted link isn't a search, and
// a real search must reach yt-dlp on stdin, never in argv.
func TestTVYouTubeSearchStdinRemainsPrivate(t *testing.T) {
	h := newTV(t)
	h.Stub("yt-dlp", "printf '%s\\n' \"$@\" > \"$HOME/yt-argv\"\n"+
		"cat > \"$HOME/yt-query\"\n"+
		"printf '%s\\n' '{\"entries\": [{\"id\": \"dQw4w9WgXcQ\", \"title\": \"found\"}]}'\n")
	got := h.input(standaloneStdinLink+"\n").Beam("tv", "ytsearch", "--stdin")
	got.Want(1, "", "lgtv: that's a link, not a search: play it with rimokon tv youtube (a YouTube video) or rimokon cast (any other link)\n")
	if _, err := os.Stat(h.Path("yt-argv")); !os.IsNotExist(err) {
		t.Errorf("a pasted link invoked yt-dlp: %v", err)
	}
	h.baseWantLaunches()

	const result = "{\"id\": \"dQw4w9WgXcQ\", \"title\": \"found\", \"channel\": \"\", \"duration\": null, \"live\": false, \"views\": null}\n"
	const argv = "--flat-playlist\n-J\n--no-warnings\n--config-locations\n-\n"
	for n, tc := range []struct {
		args         []string
		stdin, query string
	}{
		{[]string{"tv", "ytsearch", "--stdin"}, "cats s3cret-t0ken\nignored\n", "'ytsearch15:cats s3cret-t0ken'\n"},
		{[]string{"tv", "ytsearch", "--stdin"}, "cats #shorts\n", "'ytsearch15:cats #shorts'\n"},
		{[]string{"tv", "ytsearch", "--stdin"}, "it's \"quoted\" -- --flag ;x ]y\n", "'ytsearch15:it'\"'\"'s \"quoted\" -- --flag ;x ]y'\n"},
	} {
		h.input(tc.stdin).Beam(tc.args...).Want(0, result, "")
		if got := h.read("yt-query"); got != tc.query {
			t.Errorf("case %d: yt-dlp did not receive exactly the expected quoted search line", n+1)
		}
		if got := h.read("yt-argv"); got != argv {
			t.Error("yt-dlp's argv was changed or carried the search")
		}
	}
	// Neither an overlong input nor another spelling of a pasted link gets as far
	// as the external program. The first uses the public search's usage exit 2.
	for _, path := range []string{"yt-argv", "yt-query"} {
		must(t, os.Remove(h.Path(path)))
	}
	h.input(strings.Repeat("x", py.StdinLineMax+10)).Beam("youtube", "search", "--stdin").
		Want(2, "", "beam: the line on stdin is longer than 16 KB\n")
	h.input(" HTTPS://youtu.be/dQw4w9WgXcQ?si=s3cret-t0ken \n").Beam("tv", "ytsearch", "--stdin").
		Want(1, "", "lgtv: that's a link, not a search: play it with rimokon tv youtube (a YouTube video) or rimokon cast (any other link)\n")
	if _, err := os.Stat(h.Path("yt-argv")); !os.IsNotExist(err) {
		t.Errorf("invalid input invoked yt-dlp: %v", err)
	}
}

// yt-dlp sometimes echoes either a search or a URL in an error. The private
// query and the embedded URL must disappear as a whole.
func TestYouTubeSearchStdinErrorsDoNotQuoteInput(t *testing.T) {
	h := newTV(t)
	for _, tc := range []struct{ query, failure, want string }{
		{"cats " + standaloneStdinLink, "ERROR: Unsupported URL: cats " + standaloneStdinLink, "beam: ERROR: Unsupported URL: the search\n"},
		{"cats s3cret-t0ken", "ERROR: [youtube:search] query \"cats s3cret-t0ken\" page 1: Failed to parse JSON",
			"beam: ERROR: [youtube:search] query \"the search\" page 1: Failed to parse JSON\n"},
	} {
		h.File("synthetic-failure", tc.failure+"\n", 0o600)
		h.Stub("yt-dlp", "cat >/dev/null\ncat \"$HOME/synthetic-failure\" >&2\nexit 1")
		h.input(tc.query+"\n").Beam("youtube", "search", "--stdin").Want(1, "", tc.want)
	}
}
