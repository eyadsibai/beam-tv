//go:build linux

package linuxapp

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const unpairedStatus = `{"tv":{"id":"living_room","backend":"lg","reachable":false,"paired":false,"power":"","on":false},"tvs":[{"id":"living_room","kind":"lg","default":true}],"setup":{"configured":true}}`

const runPair = "Not paired: run rimokon pair"

// A TV that isn't paired is said to be that in the bar, not to be off (#884).
func TestBarSaysTheTVIsntPaired(t *testing.T) {
	src := barService(t)
	line := regexp.MustCompile(`(?s)\n  readonly property string tvSummary: (.*?)\n\n`).FindStringSubmatch(src)
	if line == nil {
		t.Fatal("no tvSummary")
	}
	english, err := os.ReadFile(contract.Repo(".config", "omarchy", "plugins", "eyad.rimokon", "i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	runNode(t, `const words = `+string(english)+`, strings = { t(k) { return words[k] } }, loaded = true, tvScreenOff = false, nowTitle = "", appName = "";
const says = (tv) => { const tvReachable = tv.reachable, tvOn = tv.on; return (`+line[1]+`) };
for (const [tv, want] of [[{ reachable: false, paired: false }, "`+runPair+`"], [{ reachable: true, on: true, paired: false }, "`+runPair+`"],
  [{ reachable: false }, "TV off"], [{ reachable: true, on: true }, "TV on"]])
  if (says(tv) !== want) throw Error(JSON.stringify(tv) + ": " + says(tv));
`)
}

// Opening the remote has the TV ask, as a person wants it then. The tries after that are the window's own.
func TestRemoteWindowAsksOnceAndSaysTheTVIsntPaired(t *testing.T) {
	s := newSmoke(t)
	s.withColourProbe()
	s.write("status.json", unpairedStatus, 0600)
	s.write("bin/beam", strings.Replace(fakeBeam, `  "tv pipe")
`, `  "tv pipe")
    echo "asks=${BEAM_NO_PAIRING:-yes}" >> "$HOME/calls.log"; echo "lgtv: pairing refused: 403 User denied access" >&2; exit 1 ;;
  "tv pipe never")
`, 1), 0755)
	s.start("remote")
	requireCalls(t, s, "asks=yes", "asks=1")
	if seen := s.colours(); !slices.ContainsFunc(seen.Texts, func(x seenText) bool { return x.Text == runPair }) {
		t.Errorf("the window doesn't say it: %+v", seen.Texts)
	}
	s.quit()
	if n := strings.Count(s.calls(), "asks=yes"); n != 1 {
		t.Errorf("the window had the TV ask %d times", n)
	}
	if strings.Contains(s.calls(), "tv on") {
		t.Error("it woke a TV that's on")
	}
}
