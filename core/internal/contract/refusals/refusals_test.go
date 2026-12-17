// What beam says when it can't take a command as far as a TV: a TV it can't find, a kind it
// doesn't know, a command the TV's kind hasn't. The Go beam says it itself, as the bash beam
// says it, and never hands the command back (#352).
package refusals

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	logFile = "state/beam/beam.log"
	// handOverEnd is the bash beam's first line after its hand-over to beam-core: what runs
	// from there is bash's
	handOverEnd = "# ---------- the log: ~/.local/state/beam/beam.log (beam logs) ----------\n"
)

// tvs are a TV of each kind, none of which answers, and one of a kind there isn't.
const tvs = `BEAM_TV=living
BEAM_TV_living="lg 127.0.0.20"
BEAM_TV_sam="samsung 127.0.0.21"
BEAM_TV_shield="androidtv 127.0.0.22"
BEAM_TV_kitchen="chromecast 127.0.0.23"
BEAM_TV_hdmi="cec 127.0.0.24"
BEAM_TV_odd="toaster 127.0.0.25"
BEAM_SONOS_arc=127.0.0.40`

const known = "known: living, sam, shield, kitchen, hdmi, odd"

// deviceTools are what a TV or a speaker is reached with: none of these commands runs one.
var deviceTools = []string{"cast", "dlna", "tv-screen", "sonos", "uv", "cec-client", "adb", "avahi-resolve",
	"systemd-run", "sunshine", "moonlight"}

type home struct {
	*contract.Home
	t *testing.T
}

// newHome is a home with tvs set up, where a run of the bash beam's own part is noted in
// bash-runs: under BEAM_IMPL=go, none may run.
func newHome(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t).With("TZ=UTC", "LC_ALL=C.UTF-8"), t: t}
	beam := h.read("install/bin/beam")
	if strings.Count(beam, handOverEnd) != 1 {
		t.Fatalf("beam has changed: no single %q line after the hand-over to beam-core", handOverEnd)
	}
	mark := `printf "%s\n" "$*" >> '` + h.Path("bash-runs") + "'\n"
	h.File("install/bin/beam", strings.Replace(beam, handOverEnd, mark+handOverEnd, 1), 0o755)
	for _, tool := range deviceTools {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("device-runs")+`'; exit 99`)
	}
	h.Config(tvs)
	t.Cleanup(func() {
		if ran := h.lines("device-runs"); len(ran) > 0 {
			t.Errorf("a command ran a device's tool: %q", ran)
		}
		if ran := h.lines("bash-runs"); contract.InGo() && len(ran) > 0 {
			t.Errorf("the bash beam did %q (handed back)", ran)
		}
	})
	return h
}

func (h *home) read(name string) string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(name))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

// lines are a file's finished lines; none when it isn't there.
func (h *home) lines(name string) []string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(name))
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		h.t.Fatal(err)
	}
	l := strings.Split(string(b), "\n")
	return l[:len(l)-1]
}

// part is who writes the log's lines: beam-core under the Go beam, the bash beam's own
// otherwise.
func part() string {
	if contract.InGo() {
		return "beam-core"
	}
	return "beam"
}

// refused runs beam with args, which ends with code, nothing on stdout and stderr, and a
// line in the log for the command: "<part> ERROR <cmd>: exit <code> in <T>: <why>".
// A line with no reason has why "".
func (h *home) refused(code int, stderr, cmd, why string, args ...string) {
	h.t.Helper()
	before := len(h.lines(logFile))
	h.Beam(args...).Want(code, "", stderr)
	got := h.lines(logFile)[before:]
	if why != "" {
		why = ": " + why
	}
	want := regexp.MustCompile(`^\S+ ` + regexp.QuoteMeta(part()) + ` ERROR \[\d+\] ` + regexp.QuoteMeta(cmd) +
		`: exit ` + strconv.Itoa(code) + ` in [0-9.]+s` + regexp.QuoteMeta(why) + `$`)
	if len(got) != 1 || !want.MatchString(got[0]) {
		h.t.Errorf("beam %s: the log's new lines are %q, want one matching %s", strings.Join(args, " "), got, want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
