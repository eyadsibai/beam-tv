//go:build linux || darwin

package apps

// beam youtube search [--on-tv] <query> | --stdin: listed here, a JSON line a video, from
// yt-dlp (a stand-in here), whatever the TV and with none at all; on the TV's own screen
// (--on-tv) only on an LG TV, covered by internal/contract/lg. The search goes to yt-dlp
// on its stdin, never on a command line, and is never said in an error.

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/installhint"
)

const (
	found = `{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60, "live": false, "views": null}` + "\n"
	// What yt-dlp is run with: the rest of its options, the search among them, on stdin
	ytArgs      = "--flat-playlist\n-J\n--no-warnings\n--config-locations\n-\n"
	searchUsage = "beam: usage: rimokon youtube search [--on-tv] <query> | --stdin\n"
)

// tvsOfEveryKind are a home's TVs, one of each kind, none of which answers.
var tvsOfEveryKind = append([]string{"[tv.living]\nkind = 'lg'\nhost = '" + lgOff + "'", "[tv.sam]\nkind = 'samsung'\nhost = '" + samsungOff + "'"}, others...)

// searcher is a home with every kind of TV and a yt-dlp that notes what it got, then says
// what answer says (one video, by default).
func searcher(t *testing.T, answer string) *contract.Home {
	t.Helper()
	h := contract.New(t)
	h.ConfigTOML(strings.Join(append([]string{"default = 'sam'"}, tvsOfEveryKind...), "\n") + "\n")
	if answer == "" {
		answer = `echo '{"entries": [{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60}, {"title": "no id"}]}'`
	}
	h.Stub("yt-dlp", `printf '%s\n' "$@" >"$HOME/yt-args"; cat >"$HOME/yt-stdin"`+"\n"+answer)
	return h
}

// ytGot is what yt-dlp was run with and given on stdin, "" for each when it didn't run.
func ytGot(t *testing.T, h *contract.Home) (args, stdin string) {
	t.Helper()
	a, _ := os.ReadFile(h.Path("yt-args"))
	s, _ := os.ReadFile(h.Path("yt-stdin"))
	os.Remove(h.Path("yt-args"))
	os.Remove(h.Path("yt-stdin"))
	return string(a), string(s)
}

func TestSearch_ListedWhateverTheTV(t *testing.T) {
	t.Parallel()
	h := searcher(t, "")
	for _, tv := range [][]string{{}, {"-t", "living"}, {"-t", "box"}, {"-t", "desk"}, {"-t", "bed"}, {"-t", "kitchen"},
		{"bed"}, {"--tv=kitchen"}} {
		args := append(append([]string{}, tv...), "youtube", "search", "cats", "#shorts", "it's")
		h.Beam(args...).Want(0, found, "")
		gotArgs, gotIn := ytGot(t, h)
		if gotArgs != ytArgs || gotIn != `'ytsearch15:cats #shorts it'"'"'s'`+"\n" {
			t.Errorf("beam %s: yt-dlp got %q, stdin %q", strings.Join(args, " "), gotArgs, gotIn)
		}
	}
	// From stdin: its first line, its spacing tidied
	h.Input("  rain   on  the roof \nmore\n").Beam("-t", "desk", "youtube", "search", "--stdin").Want(0, found, "")
	if _, in := ytGot(t, h); in != "'ytsearch15:rain on the roof'\n" {
		t.Errorf("--stdin: yt-dlp's stdin %q", in)
	}
	// A newline in an argument can't start another line of yt-dlp's options
	h.Beam("-t", "box", "youtube", "search", "cats\n--exec x").Want(0, found, "")
	if _, in := ytGot(t, h); in != "ytsearch15:cats\n" {
		t.Errorf("a newline: yt-dlp's stdin %q", in)
	}
}

// A search writes one line in the log, the bash beam's or beam-core's (never both), with
// nothing of the search in it; test_log.py's YouTubeSearchLog, moved here.
func TestSearch_OneLineInTheLog(t *testing.T) {
	t.Parallel()
	h := searcher(t, "")
	h.Beam("-t", "sam", "youtube", "search", "rain", "s3cret").Want(0, found, "")
	log, _ := os.ReadFile(h.Path("state/beam/beam.log"))
	lines := strings.Split(strings.TrimSuffix(string(log), "\n"), "\n") // a new home: this run's lines alone
	if len(lines) != 1 || !regexp.MustCompile(` beam(-core)? INFO \[\d+\] youtube search: exit 0 in \S+$`).MatchString(lines[0]) ||
		strings.Contains(string(log), "s3cret") {
		t.Errorf("beam.log:\n%s", log)
	}
}

// With no TV set up at all, too.
func TestSearch_ListedWithNoTV(t *testing.T) {
	t.Parallel()
	h := searcher(t, "")
	must(t, os.Remove(h.Path("config/beam/config.toml")))
	h.Beam("youtube", "search", "rain").Want(0, found, "")
	if _, in := ytGot(t, h); in != "ytsearch15:rain\n" {
		t.Errorf("yt-dlp's stdin %q", in)
	}
}

func TestSearch_DownloaderUsesTheConfiguredEnvironment(t *testing.T) {
	t.Parallel()
	h := searcher(t, `test "$http_proxy" = http://127.0.0.2:54321 || { echo "configured proxy absent" >&2; exit 1; }
echo '{"entries": [{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60}]}'`)
	h.ConfigTOML("[environment]\nhttp_proxy = 'http://127.0.0.2:54321'\n")
	h.Beam("youtube", "search", "rain").Want(0, found, "")
}

func TestSearch_StopsTheDownloaderOnSignal(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			h := searcher(t, "")
			must(t, syscall.Mkfifo(h.Path("yt-wait"), 0o600))
			h.Stub("yt-dlp", `cat >/dev/null
exec 3<>"$HOME/yt-wait"
echo "$$" >"$HOME/yt-ready"
read -r line <&3`)
			p := h.Start("youtube", "search", "rain")
			p.CloseInput()
			var pid int
			h.Until("yt-dlp to start", func() bool {
				data, _ := os.ReadFile(h.Path("yt-ready"))
				pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
				return pid > 0
			})
			p.Signal(sig)
			h.Within(15*time.Second, "beam to stop after the signal", p.Ended)
			p.Wait().Want(-int(sig), "", "")
			h.Within(15*time.Second, "the downloader to stop too", func() bool {
				return syscall.Kill(pid, 0) == syscall.ESRCH
			})
		})
	}
}

func TestSearch_LogsTheStdinValidationFailure(t *testing.T) {
	t.Parallel()
	h := searcher(t, "")
	const why = "the line on stdin is longer than 16 KB"
	h.Input(strings.Repeat("a", 16*1024+1)+"\n").
		Beam("youtube", "search", "--stdin").Want(2, "", "beam: "+why+"\n")
	log, err := os.ReadFile(h.Path("state/beam/beam.log"))
	must(t, err)
	if !strings.Contains(string(log), ": "+why+"\n") {
		t.Errorf("beam.log lacks the validation reason: %q", log)
	}
}

func TestSearch_EveryField(t *testing.T) {
	t.Parallel()
	h := searcher(t, `echo '{"entries": [{"id": "bbbbbbbbbbb", "title": "Ünïcode ☔ \"q\"", "channel": null, "duration": 61.5, `+
		`"live_status": "is_live", "view_count": 12}, {"id": "ccccccccccc", "title": "x", "live_status": "was_live"}]}'`)
	h.Beam("-t", "bed", "youtube", "search", "x").Want(0,
		`{"id": "bbbbbbbbbbb", "title": "Ünïcode ☔ \"q\"", "channel": "", "duration": 61.5, "live": true, "views": 12}`+"\n"+
			`{"id": "ccccccccccc", "title": "x", "channel": "", "duration": null, "live": false, "views": null}`+"\n", "")
}

// On the TV's own screen: an LG TV's YouTube app alone does it. Any other kind says so, exit
// 2, once the search itself is right, and yt-dlp isn't run.
func TestSearch_OnTheTVIsLGsAlone(t *testing.T) {
	t.Parallel()
	h := searcher(t, "")
	for tv, kind := range map[string]string{"sam": "samsung", "bed": "androidtv", "kitchen": "chromecast", "desk": "cec",
		"box": "dlna"} {
		cant := "beam: YouTube search on the TV isn't supported for " + kind +
			" TVs (LG only); without --on-tv it lists the results here\n"
		h.Beam("-t", tv, "youtube", "search", "--on-tv", "rain").Want(2, "", cant)
		h.Beam(tv, "youtube", "search", "rain", "--on-tv").Want(2, "", cant)
		h.Input("rain\n").Beam("-t", tv, "youtube", "search", "--stdin", "--on-tv").Want(2, "", cant)
		h.Beam("-t", tv, "youtube", "search", "--on-tv").Want(1, "", searchUsage)
		h.Beam("-t", tv, "youtube", "search", "--on-tv", "--stdin", "x").Want(1, "", searchUsage)
	}
	if a, _ := ytGot(t, h); a != "" {
		t.Errorf("ran yt-dlp: %q", a)
	}
}

func TestSearch_WhatsRefused(t *testing.T) {
	t.Parallel()
	h := searcher(t, "")
	h.Beam("youtube", "search").Want(1, "", searchUsage)
	h.Beam("-t", "box", "youtube", "search", " \t ").Want(1, "", searchUsage)
	h.Beam("youtube", "search", "--stdin", "rain").Want(1, "", searchUsage)
	h.Input("\n").Beam("youtube", "search", "--stdin").Want(1, "", searchUsage)
	h.Input("").Beam("-t", "bed", "youtube", "search", "--stdin").Want(1, "", searchUsage)
	h.Input("\xff\n").Beam("youtube", "search", "--stdin").Want(2, "", "beam: what came on stdin isn't UTF-8 text\n")
	h.Input(strings.Repeat("a", 20000)).Beam("-t", "desk", "youtube", "search", "--stdin").
		Want(2, "", "beam: the line on stdin is longer than 16 KB\n")
	// A link isn't a search: it's played, or cast
	h.Input("https://youtu.be/dQw4w9WgXcQ?t=s3cret\n").Beam("-t", "box", "youtube", "search", "--stdin").Want(1, "",
		"beam: that's a link, not a search: play it with rimokon tv youtube (a YouTube video) or rimokon cast (any other link)\n")
	if a, _ := ytGot(t, h); a != "" {
		t.Errorf("ran yt-dlp: %q", a)
	}
	h.Beam("-t", "nosuch", "youtube", "search", "rain").Want(2, "", "beam: no TV called 'nosuch' (known: living, sam, box, desk, bed, kitchen)\n")
}

// What goes wrong in yt-dlp is said without the search or a link; nothing is printed.
func TestSearch_WhenYtDlpFails(t *testing.T) {
	t.Parallel()
	h := searcher(t, `printf 'WARNING: x\nERROR: [youtube:search] query %s page 1 via https://www.youtube.com/s?q=s3cret failed\n' "'rain s3cret'" >&2; exit 1`)
	h.Beam("-t", "sam", "youtube", "search", "rain", "s3cret").
		Want(1, "", "beam: ERROR: [youtube:search] query 'the search' page 1 via the link failed\n")
	// The log's line has a fixed reason, never yt-dlp's words, which may hold the search (the
	// bash beam's line or beam-core's, as each command run in Go has)
	log, _ := os.ReadFile(h.Path("state/beam/beam.log"))
	if !regexp.MustCompile(`(?m) beam(-core)? ERROR \[\d+\] youtube search: exit 1 in \S+: YouTube search failed$`).Match(log) ||
		strings.Contains(string(log), "s3cret") {
		t.Errorf("beam.log:\n%s", log)
	}
	// An answer that isn't JSON: exit 2, and what's said of it is Beam's own
	h.Stub("yt-dlp", "cat >/dev/null; echo notjson")
	r := h.Beam("-t", "kitchen", "youtube", "search", "rain")
	if r.Code != 2 || r.Out != "" || !strings.HasPrefix(r.Err, "beam: ") || strings.Contains(r.Err, "rain") {
		t.Errorf("not JSON: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	os.Remove(h.Path("bin", "yt-dlp"))
	h.Beam("-t", "box", "youtube", "search", "rain").Want(1, "", "beam: YouTube search needs yt-dlp ("+installhint.YTDLP.Hint()+")\n")
}
