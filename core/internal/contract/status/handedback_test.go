//go:build linux || darwin

package status

// beam apps and beam videos are the Go beam's (Go core phase 8, part A5, #103): it doesn't hand
// them back, and says what the bash beam alone says.

import (
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestAppsAndVideos_TheGoBeamDoesThem(t *testing.T) {
	if !contract.InGo() {
		t.Skip("compares the Go beam with the bash beam (BEAM_IMPL=go)")
	}
	h := newTV(t, bashRuns)
	h.config(others, "")
	h.Stub("tv-screen", "echo '{}'")
	for _, args := range [][]string{{"apps"}, {"apps", "--json"}, {"videos"}} {
		what := "beam " + strings.Join(args, " ")
		h.remove("bash-runs")
		inGo := h.Beam(args...)
		if ran := h.lines("bash-runs"); len(ran) > 0 {
			t.Errorf("%s: the bash beam did %q (handed back, or never sent to beam-core)", what, ran)
		}
		alone := h.With("BEAM_NO_CORE=1").Beam(args...)
		if inGo.Code != alone.Code || inGo.Out != alone.Out || inGo.Err != alone.Err {
			t.Errorf("%s: with the Go beam, exit %d, %q, %q; the bash beam alone, exit %d, %q, %q", what,
				inGo.Code, inGo.Out, inGo.Err, alone.Code, alone.Out, alone.Err)
		}
	}
}

// beam youtube search, listed here, is the Go beam's for every kind of TV: a TV set up for
// casting only and a Google Cast device too, which Go handed back before part A5.
func TestSearch_TheGoBeamDoesItForEveryKind(t *testing.T) {
	h := newTV(t, goDoes)
	h.config(others, "")
	h.Stub("yt-dlp", `cat >/dev/null; echo '{"entries": [{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60}]}'`)
	for _, tv := range []string{"box", "kitchen"} {
		h.Beam("-t", tv, "youtube", "search", "rain").Want(0,
			`{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60, "live": false, "views": null}`+"\n", "")
	}
}
