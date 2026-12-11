package lg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLinkCases runs the shared pasted-link cases (tests/link_cases.json) through this copy of
// tvcommon's rules. tests/test_links.py runs the Python, JavaScript and (on macOS) Swift ones.
func TestLinkCases(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "tests", "link_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Link, Kind, ID, Reason string
		Start                  int
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		link := strings.TrimSpace(c.Link)
		kind := ""
		switch {
		case !searchLinkRe.MatchString(link):
		case !ytLinkRe.MatchString(link):
			kind = "web"
		case youtubeVideoID(link) != "":
			kind = "youtube"
		default:
			kind = "youtubeNoVideo"
		}
		if kind != c.Kind {
			t.Errorf("%q: kind %q, want %q", c.Link, kind, c.Kind)
			continue
		}
		switch kind {
		case "youtube":
			if id, err := parseYoutubeID(link); err != nil || id != c.ID {
				t.Errorf("%q: id %q (%v), want %q", c.Link, id, err, c.ID)
			}
			if start := youtubeStart(c.Link); start != c.Start {
				t.Errorf("%q: start %d, want %d", c.Link, start, c.Start)
			}
		case "youtubeNoVideo":
			if reason := youtubeNoVideoReason(link); reason != c.Reason {
				t.Errorf("%q: reason %q, want %q", c.Link, reason, c.Reason)
			}
			if _, err := parseYoutubeID(link); err == nil || err.Error() != ytNoVideo[c.Reason] {
				t.Errorf("%q: error %v, want %q", c.Link, err, ytNoVideo[c.Reason])
			}
		}
	}
}

// lgtv type --stdin: the text as it came, spaces and all (beam web types "dune " then
// "part two"); a link or search (exact false) is trimmed. The contract tests run the command.
func TestReadStdinLine(t *testing.T) {
	cases := []struct {
		in    string
		exact bool
		want  string
		err   bool
	}{
		{"dune \n", true, "dune ", false},
		{"  part two\r\n", true, "  part two", false},
		{"no newline", true, "no newline", false},
		{"  https://youtu.be/x  \n", false, "https://youtu.be/x", false},
		{"\n", true, "", true},
		{"", true, "", true},
		{"   \n", false, "", true},
		{"\xff\n", true, "", true},
	}
	for _, c := range cases {
		got, err := readStdinLine(strings.NewReader(c.in), c.exact)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("readStdinLine(%q, %v) = %q, %v", c.in, c.exact, got, err)
		}
	}
}

func TestAFailedSearchNeverNamesTheSearch(t *testing.T) {
	got := nameNoSearch("ERROR: no results for CATS  and Dogs at cats%20and%20dogs or cats+and+dogs $1", "cats and dogs")
	if got != "ERROR: no results for the search at the search or the search $1" {
		t.Fatal(got)
	}
	if got := nameNoSearch("yt-dlp failed", " "); got != "yt-dlp failed" {
		t.Fatal(got)
	}
}

// The search goes first, as a mark with no space: a search with a link in it leaves none of
// its words, and a link with the search in it leaves none of the link (tvcommon.search_error).
func TestSearchError(t *testing.T) {
	for _, c := range []struct{ err, query, want string }{
		{"ERROR: no results at https://www.youtube.com/results?search_query=cats&sp=SeCrEt9 now",
			"cats", "ERROR: no results at the link now"},
		{"ERROR: no results for cats at https://www.youtube.com/results?q=cats",
			"cats", "ERROR: no results for the search at the link"},
		{"ERROR: no results for Cats https://example.test/?t=SeCrEt9",
			"cats  https://example.test/?t=SeCrEt9", "ERROR: no results for the search"},
		{"ERROR: no results for cats beamsearchmark0 at https://x.test/?q=cats%20dogs&k=SeCrEt9",
			"cats dogs", "ERROR: no results for cats  at the link"},
		{"ERROR: bad https://x.test/?token=SeCrEt9", "https", "ERROR: bad the link"},
		{"ERROR: no results for a at https://x.test/?a=1&k=SeCrEt9", "a",
			"ERROR: no results for the search at the link"},
		{"q=a%2Fb%20c a/b+c a%2fb+C a/b\u00a0c", "a/b c", "q=the search the search the search the search"},
		{"no results for cats dogs (catsdogs)", "cats dogs", "no results for the search (catsdogs)"},
	} {
		if got := searchError(c.err, c.query); got != c.want {
			t.Errorf("searchError(%q, %q) = %q, want %q", c.err, c.query, got, c.want)
		}
	}
}
