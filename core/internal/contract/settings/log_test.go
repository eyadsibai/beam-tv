//go:build linux || darwin

package settings

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// The line each command leaves in beam's log (beam logs).

var (
	stamp = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}\+0000 (\S+ \S+) \[\d+\] (.*)$`)
	took  = regexp.MustCompile(` in [0-9]+[.][0-9]{2}s`)
)

func (h *home) logLines() []string {
	h.t.Helper()
	var out []string
	for _, line := range h.lines(logFile) {
		m := stamp.FindStringSubmatch(line)
		if m == nil {
			h.t.Fatalf("a log line that isn't one: %q", line)
		}
		out = append(out, m[1]+" "+took.ReplaceAllString(m[2], " in T"))
	}
	return out
}

func (h *home) wantLog(want ...string) {
	h.t.Helper()
	if got := h.logLines(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		h.t.Errorf("the log is\n%q, want\n%q", got, want)
	}
}

func TestInTheLog_AChangeGetsALineAListNone(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	for _, args := range [][]string{{"tvs"}, {"speakers", "--json"}, {"use", "bed2"}, {"link", "den"}, {"forget", "bedroom"}} {
		h.Beam(args...)
	}
	h.wantLog("beam INFO use: exit 0 in T", "beam INFO link: exit 0 in T", "beam INFO forget: exit 0 in T")
	if s, l := h.mode("state"), h.mode(logFile); s != 0o700 || l != 0o600 {
		t.Errorf("the state folder's mode is %o and the log's %o, want 700 and 600", s, l)
	}
}

func TestInTheLog_WithDebugOnItNamesTheTV(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	h.With("BEAM_DEBUG=1").Beam("link", "den")
	h.wantLog("beam INFO link: exit 0 in T (tv living, lg)")
}

func TestInTheLog_ARefusalSaysWhyWithoutTheWordGiven(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	h.Beam("use", "garage")
	h.Beam("use")
	gone := "beam ERROR use: exit 2 in T: no TV called '…'"
	if !contract.InGo() {
		gone += " (" + known + ")"
	}
	h.wantLog(gone, "beam ERROR use: exit 1 in T: usage: beam use <tv>   (see: beam tvs)")
}

// beam --complete, which the shells' completions run at each Tab: the lists from the
// settings' text, which never runs
func TestCompletions_TheConfigIsntRun(t *testing.T) {
	h := newHome(t)
	ran := h.Path("ran")
	h.write(`touch "`+ran+`"`+"\n"+`echo "* fake  lg"`+"\nBEAM_TV=den\n"+`BEAM_TV_den="lg 127.0.0.20"`+"\n"+
		`BEAM_TV_kit="samsung 127.0.0.21"`+"\nBEAM_SONOS_arc=127.0.0.40\nread -r answer\n", nil)
	h.Beam("--complete", "tvs").Want(0, "* den            lg         127.0.0.20\n  kit            samsung    127.0.0.21\n", "")
	h.Beam("-t", "ki", "--complete", "tvs").WantMatch(0, `  den .*\n\* kit .*\n`, "")
	h.Beam("-t", "gone", "--complete", "tvs").WantMatch(0, `  den .*\n  kit .*\n`, "")
	h.Beam("--complete", "speakers").Want(0, "  arc            sonos      127.0.0.40\n", "")
	if _, err := os.Stat(ran); err == nil {
		t.Error("the config ran")
	}
	if h.exists(logFile) {
		t.Error("beam --complete wrote to the log")
	}
}
