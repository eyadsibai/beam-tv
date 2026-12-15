//go:build linux || darwin

// Package scenes is beam's contract on scenes: beam <scene> runs ~/.config/beam/scenes/<scene>,
// a beam command a line, and beam scenes lists them. What each prints, its exit code, and what
// its lines ran.
//
// A scene's lines here are beam cast's, which the bash beam does (cast is a stand-in that notes
// how it was run, and with which TV), and beam tvs and beam use, which the Go beam does.
//
// They pass on the bash beam as it is (BEAM_IMPL=python), and on the Go beam, which must say
// and do the same; with BEAM_IMPL=go, each test checks too that beam-core ran the scene (goRan).
package scenes

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const tvs = "  box            dlna       127.0.0.9\n  kitchen        chromecast 127.0.0.10\n"

// newHome is a home with two TVs, box (the current one) and kitchen, two speakers, and a cast
// that notes each run in the file runs: "cast [<tv> <kind> <host> <speaker>] <args>". It prints
// a line on stdout and one on stderr, and exits $STUB_EXIT.
func newHome(t *testing.T) *contract.Home {
	t.Helper()
	t.Parallel()
	h := contract.New(t)
	h.Stub("cast", `echo "cast [$BEAM_TV $BEAM_TV_KIND $BEAM_TV_HOST $BEAM_SPEAKER] $*" >>'`+h.Path("runs")+`'
echo "out of cast"; echo "err of cast" >&2; exit "${STUB_EXIT:-0}"`)
	h.Config("BEAM_TV=box", `BEAM_TV_box="dlna 127.0.0.9"`, `BEAM_TV_kitchen="chromecast 127.0.0.10"`,
		`BEAM_SPEAKER_arc="sonos 127.0.0.11"`, `BEAM_SPEAKER_den="sonos 127.0.0.12"`)
	return h
}

// scene writes the scene name; its path.
func scene(t *testing.T, h *contract.Home, name, text string) string {
	t.Helper()
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/"+name, text, 0o600)
	return h.Path("config/beam/scenes", name)
}

// ran is what cast was run with since it was last asked, a line each.
func ran(t *testing.T, h *contract.Home) []string {
	t.Helper()
	b, err := os.ReadFile(h.Path("runs"))
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	must(t, os.Remove(h.Path("runs")))
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func wantRan(t *testing.T, h *contract.Home, want ...string) {
	t.Helper()
	if got := ran(t, h); !slices.Equal(got, want) {
		t.Errorf("cast ran as %q, want %q", got, want)
	}
}

// goRan fails the test, with BEAM_IMPL=go, unless beam handed each of these to beam-core
// (beam-core beam <args>).
func goRan(t *testing.T, h *contract.Home, runs ...string) {
	t.Helper()
	if !contract.InGo() {
		return
	}
	got := h.CoreRuns()
	for _, r := range runs {
		if !slices.Contains(got, r) {
			t.Errorf("beam-core ran as %q, not as %q", got, r)
		}
	}
}

// logLine fails the test unless beam's log has a line that matches pattern, after the time.
// Its component is beam's, or beam-core's for what Go did.
func logLine(t *testing.T, h *contract.Home, pattern string) {
	t.Helper()
	b, err := os.ReadFile(h.Path("state/beam/beam.log"))
	must(t, err)
	if !regexpMust(`(?m)^\S+ beam(?:-core)? ` + pattern + `$`).Match(b) {
		t.Errorf("no line like %q in the log:\n%s", pattern, b)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
