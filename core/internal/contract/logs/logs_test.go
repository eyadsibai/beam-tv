//go:build linux || darwin

// Package logs is beam's contract for beam log and beam logs (Go core phase 8, part A1 for A2,
// #103): what each prints, its exit code, and what's in Beam's log after.
//
// The Omarchy plugin and the Mac app write to Beam's log through `beam log <part> <level>
// --stdin`, and people read it with `beam logs`; its line format is what doctor and the bundle
// read. What is redacted, and how, is the corpus's (tests/redact_corpus.json), which
// tests/test_log.py holds every implementation to; here a few of each kind go the whole way.
//
// The Go beam does these itself; with BEAM_IMPL=python the bash beam does, with beam-core
// never run. No command here reaches a TV or a speaker: their tools are tripwires.
//
// It replaced tests/contract/test_beam_logs.py test for test, under the same names
// (test_whats_refused in the class Read is TestRead_WhatsRefused). Its HandedBack class never
// ran (beam-core has had these since part A2), so it has no test here.
package logs

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	config  = "config/beam/config"
	state   = "state/beam"
	log     = state + "/beam.log"
	older   = state + "/beam.log.1"
	learned = state + "/learned"
)

const logUsage = "beam: usage: beam log COMPONENT DEBUG|INFO|WARN|ERROR --stdin | MESSAGE...\n"
const logsUsage = "usage: beam logs [-n N] [-f] [--component NAME] [--level DEBUG|INFO|WARN|ERROR] | " +
	"--bundle [FILE] [--keep-ips] | --debug-on | --debug-off | --path\n"

// line is one of the log's: its time (UTC), part and level, pid and message.
var line = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}\+0000 (\S+ \S+) \[\d+\] (.*)$`)

// deviceTools are the programs a TV or a speaker is reached with: no command here runs one.
var deviceTools = []string{"cast", "dlna", "tv-screen", "sonos", "uv", "cec-client", "adb", "avahi-resolve"}

// entry is the nth line of a log, at 10:mm:ss on 2026-12-11.
func entry(n int, part, level, text string) string {
	if part == "" {
		part = "cast"
	}
	if level == "" {
		level = "INFO"
	}
	if text == "" {
		text = fmt.Sprintf("line %d", n)
	}
	return fmt.Sprintf("2026-12-11T10:%02d:%02d.000+0000 %s %s [7] %s\n", n/60, n%60, part, level, text)
}

// home is a home with no TV, its clock in UTC.
type home struct {
	*contract.Home
	t    *testing.T
	bash bool // the bash beam does it (BEAM_IMPL=python)
}

func newHome(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t).With("TZ=UTC"), t: t, bash: !contract.InGo()}
	for _, tool := range deviceTools {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("device-runs")+`'; exit 99`)
	}
	t.Cleanup(func() {
		if b, err := os.ReadFile(h.Path("device-runs")); err == nil {
			t.Errorf("a command that only reads or writes the log ran a device's tool: %s", b)
		}
		// What was started without Beam, too: the Go beam does it all, the bash beam runs no beam-core
		for _, run := range h.CoreRuns() {
			if h.bash || !strings.HasPrefix(run, "beam ") {
				t.Errorf("beam-core ran as %q", run)
			}
		}
	})
	return h
}

func (h *home) with(env ...string) *home {
	with := *h
	with.Home = h.With(env...)
	return &with
}

func (h *home) input(text string) *home {
	with := *h
	with.Home = h.Input(text)
	return &with
}

// Beam runs beam with these arguments, and fails the test unless the Go beam did it itself
// (beam-core ran once, as beam), or, with BEAM_IMPL=python, the bash beam ran no beam-core.
func (h *home) Beam(args ...string) *contract.Result {
	h.t.Helper()
	before := len(h.CoreRuns())
	r := h.Home.Beam(args...)
	ran := h.CoreRuns()[before:]
	if h.bash {
		if len(ran) > 0 {
			h.t.Errorf("beam %s, in bash: beam-core ran as %q", strings.Join(args, " "), ran)
		}
	} else if len(ran) != 1 || !strings.HasPrefix(ran[0], "beam ") {
		h.t.Errorf("beam %s: beam-core ran as %q, want once, as beam", strings.Join(args, " "), ran)
	}
	return r
}

// put is the log, these lines, and before the one before it (beam.log.1), if given.
func (h *home) put(lines []string, before ...string) {
	h.t.Helper()
	if err := os.MkdirAll(h.Path(state), 0o700); err != nil {
		h.t.Fatal(err)
	}
	h.File(log, strings.Join(lines, ""), 0o600)
	if before != nil {
		h.File(older, strings.Join(before, ""), 0o600)
	}
}

// written is the log's lines as "<part> <LEVEL> <message>".
func (h *home) written() []string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(log))
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		m := line.FindStringSubmatch(l)
		if m == nil {
			h.t.Fatalf("not a log line: %q", l)
		}
		out = append(out, m[1]+" "+m[2])
	}
	return out
}

func (h *home) wantWritten(want ...string) {
	h.t.Helper()
	if got := h.written(); !slices.Equal(got, want) {
		h.t.Errorf("the log has\n%q\nwant\n%q", got, want)
	}
}

func (h *home) read(name string) string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(name))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

func (h *home) mode(name string) os.FileMode {
	h.t.Helper()
	fi, err := os.Stat(h.Path(name))
	if err != nil {
		h.t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func (h *home) exists(name string) bool {
	_, err := os.Lstat(h.Path(name))
	return err == nil
}

// readOnly is the config as a dotfiles manager leaves it: a link to a file nobody may write,
// in a folder nobody may write. It's that file's path.
func (h *home) readOnly(text string) string {
	h.t.Helper()
	if os.Geteuid() == 0 {
		h.t.Skip("root can write a read-only file")
	}
	store := h.Path("store")
	real := store + "/config"
	must(h.t, os.Mkdir(store, 0o755))
	must(h.t, os.WriteFile(real, []byte(text), 0o444))
	must(h.t, os.Chmod(store, 0o555))
	h.t.Cleanup(func() { os.Chmod(store, 0o755) })
	if err := os.Remove(h.Path(config)); err != nil && !os.IsNotExist(err) {
		h.t.Fatal(err)
	}
	must(h.t, os.Symlink(real, h.Path(config)))
	return real
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// lines is each entry from..to-1, as entry(n, "", "", "") makes them.
func lines(from, to int) []string {
	var out []string
	for n := from; n < to; n++ {
		out = append(out, entry(n, "", "", ""))
	}
	return out
}

// remove takes a file out of the home, if it's there.
func (h *home) remove(name string) {
	h.t.Helper()
	if err := os.Remove(h.Path(name)); err != nil && !os.IsNotExist(err) {
		h.t.Fatal(err)
	}
}

// names is what's in a folder of the home, sorted.
func (h *home) names(dir string) []string {
	h.t.Helper()
	es, err := os.ReadDir(h.Path(dir))
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func equal(got []string, want ...string) bool { return slices.Equal(got, want) }

// readFile is a file's text, by its full path.
func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return string(b)
}
