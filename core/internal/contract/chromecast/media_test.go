//go:build linux || darwin

package chromecast

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	driver "github.com/eyadsibai/beam-tv/core/internal/drivers/chromecast"
	"github.com/eyadsibai/beam-tv/core/internal/py"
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

// The caster's native connection uses the same result as the former pipe.
// Exercise it with the real TLS fixture, including a refused STOP.
func TestMedia_CasterRefusedByApp(t *testing.T) {
	h := newCast(t)
	h.playing("PLAYING")
	s, err := driver.Connect(t.Context(), h.sim.Host())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, refusal := range []struct{ reason, want string }{
		{"NOT_SUPPORTED", "NOT_SUPPORTED"},
		{"private provider note", "INVALID_REQUEST"},
	} {
		h.sim.Set(map[string]any{"refuse_media": refusal.reason})
		for _, cmd := range []string{"play", "pause", "stop", "seek"} {
			req := py.NewObject().Set("cmd", cmd)
			if cmd == "seek" {
				req.Set("t", py.Number("12.5"))
			}
			out, err := s.Do(3*time.Second, req)
			want := fmt.Sprintf("the Cast device's app refused to %s (%s)", cmd, refusal.want)
			if out != nil || err == nil || err.Error() != want {
				t.Errorf("refused %s: got %v %v, want %q", cmd, out, err, want)
			}
			if media := h.state().Media; media == nil || media.State != "PLAYING" {
				t.Errorf("refused %s changed media to %+v", cmd, media)
			}
		}
	}
	h.wantTypeCount("receiver", "LAUNCH", 0)
}

func TestMedia_NothingPlaying(t *testing.T) {
	h := newCast(t)
	h.sim.Set(map[string]any{"app": "CC1AD845", "clear": true})
	h.Beam("stop").Want(0, "", "")
	h.wantTypeCount("media", "STOP", 0)
	for _, verb := range []string{"play", "pause"} {
		h.Beam(verb).Want(1, "", "chromecast: nothing is playing on the Cast device\n")
		h.wantTypeCount("media", strings.ToUpper(verb), 0)
	}
	h.wantTypeCount("receiver", "LAUNCH", 0)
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
		verb, out, err string
		code           int
	}{
		{"status", textStatus(deviceName, "idle", "30"), "", 0},
		{"stop", "", "", 0},
		{"play", "", "chromecast: nothing is playing on the Cast device\n", 1},
		{"pause", "", "chromecast: nothing is playing on the Cast device\n", 1},
	} {
		h.reset()
		h.Beam(c.verb).Want(c.code, c.out, c.err)
		h.wantTypeCount("receiver", "LAUNCH", 0)
		if app := h.state().App; app != "" {
			t.Errorf("beam %s: device opened %q", c.verb, app)
		}
	}
}
