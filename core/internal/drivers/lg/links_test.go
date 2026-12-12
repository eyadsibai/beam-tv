package lg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/youtube"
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
		case !youtube.IsLink(link):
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
