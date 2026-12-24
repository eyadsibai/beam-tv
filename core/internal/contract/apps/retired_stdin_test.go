//go:build linux || darwin

package apps

import (
	"os"
	"strings"
	"testing"
)

func TestSearch_StdinWithNoTV(t *testing.T) {
	t.Parallel()
	h := searcher(t, `echo '{"entries": [{"id": "dQw4w9WgXcQ", "title": "found"}]}'`)
	must(t, os.Remove(h.Path("config/beam/config.toml")))
	const result = "{\"id\": \"dQw4w9WgXcQ\", \"title\": \"found\", \"channel\": \"\", \"duration\": null, \"live\": false, \"views\": null}\n"
	for _, tc := range []struct{ input, want string }{
		{"cats s3cret-t0ken", "'ytsearch15:cats s3cret-t0ken'\n"},
		{"cats #shorts", "'ytsearch15:cats #shorts'\n"},
		{"it's \"quoted\" -- --flag ;x ]y", `'ytsearch15:it'"'"'s "quoted" -- --flag ;x ]y'` + "\n"},
	} {
		h.Input(tc.input+"\n").Beam("youtube", "search", "--stdin").Want(0, result, "")
		args, input := ytGot(t, h)
		if args != ytArgs || input != tc.want {
			t.Error("yt-dlp arguments changed or search was not quoted on stdin")
		}
	}
	const linkError = "beam: that's a link, not a search: play it with rimokon tv youtube (a YouTube video) or rimokon cast (any other link)\n"
	for _, link := range []string{
		"https://example.com/watch?v=dQw4w9WgXcQ&token=s3cret-t0ken",
		" HTTPS://youtu.be/dQw4w9WgXcQ?si=s3cret-t0ken ",
	} {
		h.Input(link+"\n").Beam("youtube", "search", "--stdin").Want(1, "", linkError)
		if args, input := ytGot(t, h); args != "" || input != "" {
			t.Error("a link reached yt-dlp as a search")
		}
	}
	h.Input(strings.Repeat("x", 16*1024+10)).Beam("youtube", "search", "--stdin").
		Want(2, "", "beam: the line on stdin is longer than 16 KB\n")
	if args, input := ytGot(t, h); args != "" || input != "" {
		t.Error("invalid input reached yt-dlp")
	}
}

// The old no-TV stdin contract also exercised both forms of yt-dlp's
// failed query. The LG contract protects those messages while a TV is
// configured; here the command must work without any saved TV at all.
func TestSearch_StdinFailuresWithNoTV(t *testing.T) {
	t.Parallel()
	h := searcher(t, `cat "$HOME/search-failure" >&2; exit 1`)
	must(t, os.Remove(h.Path("config/beam/config.toml")))
	for _, tc := range []struct{ query, failure, want string }{
		{
			"cats https://example.com/watch?v=dQw4w9WgXcQ&token=s3cret-t0ken",
			"ERROR: Unsupported URL: cats https://example.com/watch?v=dQw4w9WgXcQ&token=s3cret-t0ken",
			"beam: ERROR: Unsupported URL: the search\n",
		},
		{
			"cats s3cret-t0ken",
			`ERROR: [youtube:search] query "cats s3cret-t0ken" page 1: Failed to parse JSON`,
			`beam: ERROR: [youtube:search] query "the search" page 1: Failed to parse JSON` + "\n",
		},
	} {
		h.File("search-failure", tc.failure+"\n", 0o600)
		h.Input(tc.query+"\n").Beam("youtube", "search", "--stdin").Want(1, "", tc.want)
		args, input := ytGot(t, h)
		if args != ytArgs || input != "'ytsearch15:"+tc.query+"'\n" {
			t.Error("a failed query was changed or exposed in yt-dlp arguments")
		}
	}
	log, err := os.ReadFile(h.Path("state/beam/beam.log"))
	must(t, err)
	if strings.Contains(string(log), "s3cret-t0ken") || strings.Contains(string(log), "cats") {
		t.Error("a failed search was copied to beam.log")
	}
}
