//go:build linux || darwin

package chromecast

import (
	"fmt"
	"slices"
	"testing"
)

const badVolume = "chromecast: the volume is a number from 0 to 100, up or down\n"

func (h *home) wantTypeCount(namespace, kind string, want int) {
	h.t.Helper()
	types := h.types(namespace)
	got := 0
	for _, typ := range types {
		if typ == kind {
			got++
		}
	}
	if got != want {
		h.t.Errorf("%s sent %v; want %d %s messages", namespace, types, want, kind)
	}
}

func TestSound_Volume(t *testing.T) {
	h := newCast(t)
	for _, args := range [][]string{{"vol"}, {"volume"}, {"tv", "vol"}} {
		h.Beam(args...).Want(0, "30\n", "")
	}
	h.wantTypeCount("receiver", "SET_VOLUME", 0)
	for _, c := range []struct {
		level string
		want  int
	}{{"45", 45}, {"0", 0}, {"100", 100}, {"150", 100}} {
		h.Beam("vol", c.level).Want(0, fmt.Sprintf("%d\n", c.want), "")
		h.wantVolume(c.want, false)
	}
	h.reset()
	for _, c := range []struct {
		args []string
		want int
	}{{[]string{"tv", "volume"}, 30}, {[]string{"tv", "volume", "45"}, 45}, {[]string{"tv", "vol", "up"}, 50}} {
		h.Beam(c.args...).Want(0, fmt.Sprintf("%d\n", c.want), "")
		h.wantVolume(c.want, false)
	}
	h.reset()
	h.sim.Set(map[string]any{"muted": true})
	h.Beam("vol").Want(0, "30\n", "")
}

func TestSound_StepsOfFiveAndClamping(t *testing.T) {
	h := newCast(t)
	for _, c := range []struct {
		arg          string
		before, want int
	}{{"up", 30, 35}, {"down", 30, 25}, {"up", 98, 100}, {"down", 3, 0}} {
		h.reset()
		h.sim.Set(map[string]any{"volume": c.before})
		h.Beam("vol", c.arg).Want(0, fmt.Sprintf("%d\n", c.want), "")
		h.wantVolume(c.want, false)
		h.wantTypeCount("receiver", "SET_VOLUME", 1)
	}
}

func TestSound_BadLevelAndUsage(t *testing.T) {
	h := newCast(t)
	// A decimal like 5.5 is also an abbreviated non-loopback IPv4 address.
	for _, arg := range []string{"loud", "-5", ".5", "127.5", "+"} {
		h.Beam("vol", arg).Want(2, "", badVolume)
	}
	h.wantTypeCount("receiver", "SET_VOLUME", 0)
	h.reset()
	for _, args := range [][]string{{"vol", "5", "6"}, {"volume", "up", "5"}, {"tv", "vol", "5", "6"}} {
		h.Beam(args...).Want(2, "", "beam: usage: rimokon vol [N|up|down]\n")
	}
	h.wantNoMessages()
}

func TestSound_Unreachable(t *testing.T) {
	h := newCast(t)
	h.sim.Set(map[string]any{"refuse": true})
	// Connection failure comes before validating the level.
	for _, args := range [][]string{{"vol", "loud"}, {"vol"}, {"vol", "20"}, {"mute"}, {"unmute"}} {
		h.Beam(args...).Want(1, "", unreachable(h.sim.Host()))
	}
}

func TestSound_MuteAndUnmute(t *testing.T) {
	h := newCast(t)
	for _, prefix := range [][]string{nil, {"tv"}} {
		h.reset()
		h.Beam(slices.Concat(prefix, []string{"mute"})...).Want(0, "", "")
		h.wantVolume(30, true)
		h.Beam(slices.Concat(prefix, []string{"unmute"})...).Want(0, "", "")
		h.wantVolume(30, false)
		h.wantTypeCount("receiver", "SET_VOLUME", 2)
	}
}

func TestSound_Refused(t *testing.T) {
	h := newCast(t)
	h.sim.Set(map[string]any{"refuse_volume": true})
	for _, c := range []struct {
		args []string
		verb string
	}{
		{[]string{"vol", "45"}, "change its volume"},
		{[]string{"vol", "up"}, "change its volume"},
		{[]string{"mute"}, "mute"},
		{[]string{"unmute"}, "unmute"},
	} {
		h.Beam(c.args...).Want(1, "", fmt.Sprintf("chromecast: the Cast device didn't %s (the device refused it)\n", c.verb))
		h.wantVolume(30, false)
	}
	h.wantTypeCount("receiver", "SET_VOLUME", 4)
}
