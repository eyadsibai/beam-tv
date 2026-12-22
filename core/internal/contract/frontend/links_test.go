//go:build linux || darwin

package frontend

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

const (
	linkBegin = "// ---- pasted links: core/internal/shared/youtube"
	linkEnd   = "// ---- pasted links: end ----"
)

var linkServicePath = []string{".config", "omarchy", "plugins", "eyad.rimokon", "Service.qml"}
var linkWebPath = []string{"core", "internal", "web", "web.html"}

// Read the actual files in the checkout. A symlink to an old installation or
// another copy of these rules would hide a mismatch in the shipped source.
func readLinkSource(t *testing.T, parts ...string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(contract.Repo())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(append([]string{root}, parts...)...)
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != path {
		t.Fatalf("%v: pasted-link source must be in its declared layout", parts)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("%v: pasted-link source isn't a regular file", parts)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func linkBlock(t *testing.T, path []string) string {
	t.Helper()
	text := readLinkSource(t, path...)
	start, finish := strings.Index(text, linkBegin), strings.Index(text, linkEnd)
	if start < 0 || finish < start || strings.Count(text, linkBegin) != 1 || strings.Count(text, linkEnd) != 1 {
		t.Fatalf("%v: missing or ambiguous pasted-link block", path)
	}
	start = strings.LastIndex(text[:start], "\n") + 1
	lines := strings.Split(text[start:finish+len(linkEnd)], "\n")
	pad := len(lines[0]) - len(strings.TrimLeftFunc(lines[0], unicode.IsSpace))
	for i, line := range lines {
		lines[i] = line[min(pad, len(line)):]
	}
	return strings.Join(lines, "\n")
}

func TestPastedLinkJavaScriptRules(t *testing.T) {
	data := readLinkSource(t, "tests", "link_cases.json")
	var cases []struct{ Link, Kind, ID, Reason *string }
	decode(t, []byte(data), &cases)
	if len(cases) == 0 {
		t.Fatal("no shared link cases")
	}
	for i, c := range cases {
		if c.Link == nil || c.Kind == nil || c.ID == nil || c.Reason == nil {
			t.Fatalf("shared link case %d is missing a string field", i)
		}
	}
	const check = `
const cases = JSON.parse(require('fs').readFileSync(0, 'utf8'));
console.log(JSON.stringify(cases.map((c) => {
  const k = linkKind(c.link), t = c.link.trim();
  return {kind: k, id: k === 'youtube' ? youTubeVideoId(t) : '',
          reason: k === 'youtubeNoVideo' ? youTubeNoVideoReason(t) : ''};
})));
`
	for _, tc := range []struct {
		name string
		path []string
	}{{"bar", linkServicePath}, {"web", linkWebPath}} {
		t.Run(tc.name, func(t *testing.T) {
			var got []map[string]string
			decode(t, node(t, data, "-e", noFetch+"\n"+linkBlock(t, tc.path)+"\n"+check), &got)
			if len(got) != len(cases) {
				t.Fatalf("got %d cases, want %d", len(got), len(cases))
			}
			for i, c := range cases {
				want := map[string]string{"kind": *c.Kind, "id": *c.ID, "reason": *c.Reason}
				if !maps.Equal(got[i], want) {
					t.Errorf("%q: got %v, want %v", *c.Link, got[i], want)
				}
			}
		})
	}
}

func TestPastedLinksShareTheSameJavaScript(t *testing.T) {
	if bar, web := linkBlock(t, linkServicePath), linkBlock(t, linkWebPath); bar != web {
		t.Error("the bar and beam web's pasted-link JavaScript differ")
	}
}

func TestPastedLinkWindowsAskTheService(t *testing.T) {
	for _, name := range []string{"RemoteWindow.qml", "CastWindow.qml"} {
		t.Run(name, func(t *testing.T) {
			path := append(append([]string{}, linkServicePath[:len(linkServicePath)-1]...), name)
			text := readLinkSource(t, path...)
			if !strings.Contains(text, "svc.linkKind(") || strings.Contains(text, `youtu\.be`) {
				t.Errorf("%s must use the service's pasted-link rules", name)
			}
		})
	}
}
