//go:build linux || darwin

// Package config is beam's contract on the settings files (~/.config/beam/config, and the
// learned file beside the state): plain NAME=value lines, comments and blank lines, which Beam
// reads and never runs. A line that's anything else stops every command that reads them, with
// the file and the line, and how to write it plainly; nothing in the file runs.
package config

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const tvs = `BEAM_TV_box="dlna 127.0.0.9"`

// newHome is a home whose config is lines, with a cast that notes it ran (ran).
func newHome(t *testing.T, lines ...string) *contract.Home {
	t.Helper()
	t.Parallel()
	h := contract.New(t)
	h.Stub("cast", `echo "cast $*" >>'`+h.Path("runs")+`'`)
	h.Config(lines...)
	return h
}

func ran(t *testing.T, h *contract.Home) string {
	t.Helper()
	b, err := os.ReadFile(h.Path("runs"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// Commands of the Go beam's that read the settings: each says the same, exit 2. (The bash
// beam's own, cast say, still source them until PR B takes it away, with BEAM_NO_CORE=1 too.)
var commands = [][]string{{"status"}, {"tvs"}, {"vol", "5"}, {"-t", "box", "status"}, {"use", "box"},
	{"library", "list"}, {"logs", "--debug-on"}}

// goOnly skips a refusal on the bash beam, which still sources the settings until PR B takes it
// away (it runs only with BEAM_NO_CORE=1 then, or without beam-core).
func goOnly(t *testing.T) {
	t.Helper()
	if !contract.InGo() {
		t.Skip("the bash beam sources the settings until PR B")
	}
}

func refused(t *testing.T, h *contract.Home, line int, why string) {
	t.Helper()
	conf := h.Path("config/beam/config")
	before, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range commands {
		h.Beam(args...).Want(2, "", "beam: "+conf+":"+strconv.Itoa(line)+": "+why+"\n")
	}
	if after, _ := os.ReadFile(conf); string(after) != string(before) { // beam use, logs --debug-on
		t.Errorf("the config is now %q", after)
	}
	if got := ran(t, h); got != "" {
		t.Errorf("ran %q", got)
	}
	if _, err := os.Stat(h.Path("ran-it")); err == nil {
		t.Error("the config ran")
	}
}

// A value with a variable: the line it means, written plainly
func TestAVariable(t *testing.T) {
	goOnly(t)
	for _, c := range []struct {
		lines []string
		line  int
		plain string
	}{
		{[]string{"BEAM_TV=box", tvs, "PORT=8799", `DLNA_PORT="$PORT"`}, 4, `DLNA_PORT=8799`},
		{[]string{"BEAM_TV=box", tvs, "TV=box", "BEAM_TV=$TV"}, 4, `BEAM_TV=box`},
		{[]string{"BEAM_TV=box", tvs, `CAST_DIR="${HOME}/films"`}, 3, `CAST_DIR=HOMEDIR/films`},
	} {
		t.Run(c.lines[len(c.lines)-1], func(t *testing.T) {
			h := newHome(t, c.lines...)
			plain := strings.ReplaceAll(c.plain, "HOMEDIR", h.Path())
			refused(t, h, c.line, "settings are plain values, which Beam doesn't run as shell: write it as "+plain)
		})
	}
}

// What only a shell could make of it: the value written out, by hand
func TestACommand(t *testing.T) {
	goOnly(t)
	for _, c := range []struct {
		lines []string
		line  int
		why   string
	}{
		{[]string{"BEAM_TV=box", tvs, `CAST_HWENC="$(touch ran-it; echo vaapi)"`}, 3,
			"settings are plain values, which Beam doesn't run as shell: write the value out, as CAST_HWENC=value"},
		{[]string{"BEAM_TV=box", tvs, "CAST_HWENC=`touch ran-it`"}, 3,
			"settings are plain values, which Beam doesn't run as shell: write the value out, as CAST_HWENC=value"},
		{[]string{"BEAM_TV=box", "touch ran-it", tvs}, 2,
			"settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't"},
		{[]string{"BEAM_TV=box", tvs, "DLNA_PORT=8799 CAST_HWENC=vaapi"}, 3,
			"settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't"},
		{[]string{"BEAM_TV=box", tvs, `[ -n "$X" ] && BEAM_TV=box`}, 3,
			"settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't"},
	} {
		t.Run(strings.Join(c.lines, "; "), func(t *testing.T) {
			refused(t, newHome(t, c.lines...), c.line, c.why)
		})
	}
}

// Plain ones, as before: quotes of either kind, export, comments
func TestPlain(t *testing.T) {
	h := newHome(t, "# my TVs", "", "export BEAM_TV=box", `BEAM_TV_box='dlna 127.0.0.9'   # the box`,
		`CAST_HWENC="vaapi"`, "DLNA_PORT=8799")
	h.Beam("cast", "pause").Want(0, "", "")
	if got := ran(t, h); got != "cast pause\n" {
		t.Errorf("ran %q", got)
	}
}
