package youtube

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLinkCases runs the shared pasted-link cases (tests/link_cases.json) through these rules.
// core/internal/contract/frontend checks the JavaScript copies; macos/test-shell.sh
// checks the Swift copy.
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
		case !IsLink(link):
		case !LinkRe.MatchString(link):
			kind = "web"
		case VideoID(link) != "":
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
			if id, err := ParseID(link); err != nil || id != c.ID {
				t.Errorf("%q: id %q (%v), want %q", c.Link, id, err, c.ID)
			}
			if start := Start(c.Link); start != c.Start {
				t.Errorf("%q: start %d, want %d", c.Link, start, c.Start)
			}
		case "youtubeNoVideo":
			if reason := NoVideoReason(link); reason != c.Reason {
				t.Errorf("%q: reason %q, want %q", c.Link, reason, c.Reason)
			}
			if _, err := ParseID(link); err == nil || err.Error() != NoVideoText[c.Reason] {
				t.Errorf("%q: error %v, want %q", c.Link, err, NoVideoText[c.Reason])
			}
		}
	}
}
