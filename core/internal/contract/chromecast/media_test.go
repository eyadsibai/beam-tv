//go:build linux || darwin

package chromecast

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The simulator records this URL without fetching it.
const mediaURL = "http://127.0.0.1:8080/media/a.mp4"

func (h *home) playing(state string) {
	h.t.Helper()
	h.sim.Set(map[string]any{"playing": map[string]string{"url": mediaURL, "state": state}, "clear": true})
}

func TestMedia_PausePlayStop(t *testing.T) {
	h := newCast(t)
	for _, prefix := range [][]string{nil, {"tv"}} {
		for _, c := range []struct {
			verb, before, after string
		}{{"pause", "PLAYING", "PAUSED"}, {"play", "PAUSED", "PLAYING"}, {"stop", "PLAYING", ""}} {
			h.reset()
			h.playing(c.before)
			h.Beam(slices.Concat(prefix, []string{c.verb})...).Want(0, "", "")
			media := h.state().Media
			if c.after == "" && media != nil || c.after != "" && (media == nil || media.State != c.after) {
				t.Errorf("%s: media = %+v; want state %q", c.verb, media, c.after)
			}
			if types := h.types("media"); !slices.Contains(types, strings.ToUpper(c.verb)) {
				t.Errorf("%s: media messages %v", c.verb, types)
			}
		}
	}
}

func TestMedia_RefusedByApp(t *testing.T) {
	h := newCast(t)
	for _, refusal := range []struct{ reason, want string }{
		{"NOT_SUPPORTED", "NOT_SUPPORTED"},
		{"INVALID_MEDIA_SESSION_ID", "INVALID_MEDIA_SESSION_ID"},
		{"private provider note", "INVALID_REQUEST"},
	} {
		for _, c := range []struct{ verb, before string }{
			{"pause", "PLAYING"}, {"play", "PAUSED"}, {"stop", "PLAYING"},
		} {
			h.reset()
			h.playing(c.before)
			h.sim.Set(map[string]any{"refuse_media": refusal.reason})
			h.Beam("tv", c.verb).Want(1, "",
				fmt.Sprintf("chromecast: the Cast device's app refused to %s (%s)\n", c.verb, refusal.want))
			if media := h.state().Media; media == nil || media.State != c.before {
				t.Errorf("refused %s changed media to %+v, want %s", c.verb, media, c.before)
			}
			h.wantTypeCount("media", strings.ToUpper(c.verb), 1)
			h.wantTypeCount("receiver", "LAUNCH", 0)
		}
	}
	// Reset clears the scripted refusal and allows the next media command.
	h.reset()
	h.playing("PLAYING")
	h.Beam("tv", "pause").Want(0, "", "")
	if media := h.state().Media; media == nil || media.State != "PAUSED" {
		t.Errorf("pause after reset: %+v", media)
	}
}

func TestMedia_NothingPlaying(t *testing.T) {
	h := newCast(t)
	h.sim.Set(map[string]any{"app": "CC1AD845", "clear": true})
	h.Beam("stop").Want(0, "", "")
	h.wantTypeCount("media", "STOP", 0)
	for _, verb := range []string{"play", "pause"} {
		h.Beam(verb).Want(1, "", fmt.Sprintf("chromecast: the Cast device didn't %s (Failed to execute %s.)\n", verb, verb))
	}
}

func TestMedia_Unreachable(t *testing.T) {
	h := newCast(t)
	h.sim.Set(map[string]any{"refuse": true})
	for _, verb := range []string{"play", "pause", "stop"} {
		h.Beam(verb).Want(1, "", unreachable(h.sim.Host()))
	}
}

func TestMedia_IdleDeviceLaunchesNothing(t *testing.T) {
	h := newCast(t)
	for _, c := range []struct {
		verb string
		code int
	}{{"status", 0}, {"stop", 0}, {"play", 1}, {"pause", 1}} {
		h.reset()
		if r := h.Beam(c.verb); r.Code != c.code {
			t.Errorf("beam %s: exit %d, want %d: %q", c.verb, r.Code, c.code, r.Err)
		}
		h.wantTypeCount("receiver", "LAUNCH", 0)
		if app := h.state().App; app != "" {
			t.Errorf("beam %s: device opened %q", c.verb, app)
		}
	}
}
