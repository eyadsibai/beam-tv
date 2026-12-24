//go:build linux || darwin

package chromecast

import (
	"slices"
	"testing"
)

// The lounge runs past the simulator and hits the dead HTTPS proxy. The error
// text from the OS can vary, so check the device's words around it.
const loungeDown = `(?s)chromecast: the YouTube app didn't take the video \(.+\)\n`

func (h *home) wantYouTube(launches int) {
	h.t.Helper()
	s := h.state()
	if s.App != "233637DE" || !slices.Equal(s.ScreenIDs, []string{"sim-screen-1"}) {
		h.t.Errorf("YouTube app %q, screen IDs %v", s.App, s.ScreenIDs)
	}
	h.wantTypeCount("receiver", "LAUNCH", launches)
	if got := h.types(mdx); !slices.Equal(got, []string{"getMdxSessionStatus"}) {
		h.t.Errorf("MDX messages %v; want getMdxSessionStatus", got)
	}
}

func TestYouTube_LinksAndID(t *testing.T) {
	h := newCast(t)
	for _, args := range [][]string{
		{"youtube", video}, {"tv", "youtube", video}, {"youtube", "https://youtu.be/" + video + "?t=42"},
		{"youtube", "https://www.youtube.com/watch?v=" + video + "&list=PL1"},
	} {
		h.reset()
		h.Beam(args...).WantMatch(1, "", loungeDown)
		h.wantYouTube(1)
	}
	h.reset()
	h.Input("https://www.youtube.com/watch?v="+video+"\n").Beam("youtube", "--stdin").WantMatch(1, "", loungeDown)
	h.wantYouTube(1)
}

func TestYouTube_AlreadyOpenOrNeverSendsScreenID(t *testing.T) {
	h := newCast(t)
	h.sim.Set(map[string]any{"app": "233637DE", "clear": true})
	h.Beam("youtube", video).WantMatch(1, "", loungeDown)
	h.wantYouTube(0)
	h.reset()
	h.sim.Set(map[string]any{"no_mdx": true})
	h.Beam("youtube", video).WantMatch(1, "", loungeDown)
	if ids := h.state().ScreenIDs; len(ids) != 0 {
		t.Errorf("unexpected screen IDs %v", ids)
	}
}

func TestYouTube_UsageAndInvalidInput(t *testing.T) {
	h := newCast(t)
	for _, text := range []string{"", "\n"} {
		h.Input(text).Beam("youtube", "--stdin").Want(2, "", "chromecast: nothing came on stdin\n")
	}
	for _, arg := range []string{"notalink", "https://example.com/watch?v=x"} {
		h.Beam("youtube", arg).Want(2, "", "chromecast: can't find a YouTube video id in the link\n")
	}
	h.wantNoMessages()
	for _, args := range [][]string{{"tv", "youtube"}, {"tv", "youtube", video, "extra"}} {
		h.Beam(args...).Want(1, "", "beam: usage: rimokon tv youtube <url|id>\n")
	}
}

func TestYouTube_Unreachable(t *testing.T) {
	h := newCast(t)
	h.sim.Set(map[string]any{"refuse": true})
	h.Beam("youtube", video).Want(1, "", unreachable(h.sim.Host()))
}
