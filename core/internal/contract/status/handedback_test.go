//go:build linux || darwin

package status

// What the Go beam hands back to the bash beam, until beam-core has it (Go core phase 8,
// part A5, #103).

import (
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestHandedBack_TheBashBeamDoesThem(t *testing.T) {
	if !contract.InGo() {
		t.Skip("compares the Go beam with the bash beam (BEAM_IMPL=go)")
	}
	h := newTV(t, bashRuns)
	h.config(others, "")
	h.Stub("tv-screen", "echo '{}'")
	h.Stub("dlna", "exit 1") // box's off
	for _, args := range [][]string{{"-t", "box", "status", "--json"}, {"apps"}, {"apps", "--json"}, {"videos"}} {
		what := "beam " + strings.Join(args, " ")
		h.remove("bash-runs")
		inGo := h.Beam(args...)
		if len(h.lines("bash-runs")) == 0 {
			t.Errorf("%s: the bash beam didn't run it (has beam-core got it? then it's tested in Go too)", what)
		}
		alone := h.With("BEAM_NO_CORE=1").Beam(args...)
		if inGo.Code != alone.Code || inGo.Out != alone.Out || inGo.Err != alone.Err {
			t.Errorf("%s: with the Go beam, exit %d, %q, %q; the bash beam alone, exit %d, %q, %q", what,
				inGo.Code, inGo.Out, inGo.Err, alone.Code, alone.Out, alone.Err)
		}
	}
}
