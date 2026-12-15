//go:build linux || darwin

package lg

import (
	"strings"
	"testing"
	"time"
)

func TestYouTubeSearch_AwakeTVRegistersOnce(t *testing.T) {
	h := newTV(t)
	before := h.state().Registrations
	h.yt().Beam("youtube", "search", "--on-tv", "rain").Want(0, searched, "")
	h.wantSearch("rain")
	if got := h.state().Registrations - before; got != 1 {
		t.Errorf("search registered %d times, want once", got)
	}
}

func TestYouTubeSearch_AwakeTVThatForgotItsKeyPromptsOnce(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"forget": true})
	before := h.state().Prompts
	h.yt().Beam("youtube", "search", "--on-tv", "rain").Want(0, searched, prompt)
	h.wantSearch("rain")
	if got := h.state().Prompts - before; got != 1 {
		t.Errorf("search prompted %d times, want once", got)
	}
}

func TestYouTubeSearch_WakesQuickStartStandbyBeforeSearch(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.sim.Set(to{"quick_start": true, "power": "Active Standby", "standby_dial": false})
	p := h.yt().with(noWOL).start("youtube", "search", "--on-tv", "rain")
	const waking = "the TV is off: turning it on\n"
	h.Within(10*time.Second, "search says it is waking the TV", func() bool {
		return strings.HasPrefix(p.Out(), waking) || p.Ended()
	})
	if p.Out() != waking {
		t.Fatalf("while the TV is in standby: stdout %q, stderr %q; want %q", p.Out(), p.Err(), waking)
	}
	if st := h.state(); st.Power != "Active Standby" || len(st.Launches) != 0 {
		t.Fatalf("before waking: power %q, launches %v", st.Power, st.Launches)
	}
	h.sim.Set(to{"power": "on"})
	p.Wait().Want(0, waking+searched, "")
	h.wantSearch("rain")
}

func TestYouTubeSearch_QuickStartStandbyWithoutMAC(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"quick_start": true, "power": "Active Standby", "standby_dial": false})
	h.yt().with(noWOL).Beam("youtube", "search", "--on-tv", "rain").Want(1, "", notOn)
	if st := h.state(); st.Power != "Active Standby" || len(st.Launches) != 0 {
		t.Errorf("without a MAC: power %q, launches %v", st.Power, st.Launches)
	}
}
