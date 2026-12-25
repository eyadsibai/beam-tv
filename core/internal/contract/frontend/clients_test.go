//go:build linux || darwin

package frontend

import (
	"encoding/json"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The links that every client is given, as the extension takes them. rimokon web checks what it's sent
// once more.
func TestExtensionLinksThatEveryClientIsGiven(t *testing.T) {
	var links, youtube []string
	for _, l := range contract.ClientLinks {
		links = append(links, l.Link)
	}
	for _, l := range contract.YouTubeLinks {
		youtube = append(youtube, l.Link)
	}
	given, err := json.Marshal([][]string{links, youtube})
	if err != nil {
		t.Fatal(err)
	}
	var got [2][]bool
	commonJS(t, `const [links, youtube] = `+string(given)+`;
console.log(JSON.stringify([links.map((l) => c.linkFor({linkUrl: l, pageUrl: "page"}) === l && c.isWebLink(l)),
  youtube.map((l) => c.YOUTUBE.test(l))]));`, &got)
	if len(got[0]) != len(links) || len(got[1]) != len(youtube) {
		t.Fatalf("answers for %d and %d links, want %d and %d", len(got[0]), len(got[1]), len(links), len(youtube))
	}
	for i, l := range contract.ClientLinks {
		if got[0][i] != l.Extension {
			t.Errorf("%q: taken %v, want %v", l.Link, got[0][i], l.Extension)
		}
	}
	for i, l := range contract.YouTubeLinks {
		if got[1][i] != l.Start {
			t.Errorf("a start for %q: %v, want %v", l.Link, got[1][i], l.Start)
		}
	}
}
