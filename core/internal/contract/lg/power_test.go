//go:build linux || darwin

package lg

// beam on and off, and beam tv on and off.

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestPower_Off(t *testing.T) {
	for _, args := range [][]string{{"off"}, {"tv", "off"}} {
		t.Run(name(args), func(t *testing.T) {
			h := newTV(t)
			h.Beam(args...).Want(0, "", "")
			h.untilOff()
		})
	}
}

func TestPower_OffWhenItsOff(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "off"})
	h.Beam("off").WantMatch(1, "", unreachable(h.host))
}

func TestPower_OffRefused(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"errors": to{"ssap://system/turnOff": "401 insufficient permissions"}})
	h.Beam("off").Want(1, "", "lgtv: off failed: 401 insufficient permissions\n")
	h.wantPower("Active")
}

func TestPower_OnWithoutASavedMAC(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"on"}, {"tv", "on"}} {
		h.Beam(args...).Want(1, "", noMAC)
	}
}

func TestPower_OnForATVGivenByLgtvHost(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.with("LGTV_HOST="+nowhere).Beam("on").Want(1, "", "lgtv: Wake-on-LAN needs the MAC address of the TV at "+nowhere+
		", which is only saved for the configured TV (LGTV_HOST points elsewhere)\n")
}

func TestPower_OnSendsTheWakePacket(t *testing.T) {
	// Sent for real: beam's tests leave out every address past loopback (BEAM_NO_DISCOVERY),
	// and the run has a network of its own, so it goes to the simulator's /24 on loopback
	// alone. macOS has no loopback address but 127.0.0.1 to send from.
	h := newTV(t)
	if contract.OneLoopback() {
		h = h.with(noWOL)
	}
	h.withMAC()
	h.Beam("on").Want(0, woken, "")
	h.Beam("tv", "on").Want(0, woken, "")
}

// on is beam <args> for a TV with its MAC saved, after the wake packet (made, not sent),
// which asks a TV that answers whether its screen is off and turns it on (#131); and how
// long it took.
func (h *home) on(out string, args ...string) time.Duration {
	h.t.Helper()
	h.withMAC()
	start := time.Now()
	h.with(noWOL).Beam(args...).Want(0, out, "")
	return time.Since(start)
}

func TestPower_OnTurnsTheScreenOnInScreenOff(t *testing.T) {
	for _, args := range [][]string{{"on"}, {"tv", "on"}} {
		t.Run(name(args), func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(to{"power": "Screen Off"})
			// The screen comes on, and no wake packet goes (nor its hint)
			h.on("the screen was off: turned it on\n", args...)
			h.wantPower("Active")
		})
	}
}

func TestPower_OnLeavesStandbyAlone(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "Active Standby"})
	h.on(woken, "tv", "on")
	h.wantPower("Active Standby")
}

// wantNothingAsked checks that the TV wasn't asked to pair, and its screen is still off.
func (h *home) wantNothingAsked(registrations int) {
	h.t.Helper()
	if s := h.state(); s.Registrations != registrations || s.Power != "Screen Off" {
		h.t.Errorf("registrations %d, power %q; want %d, Screen Off", s.Registrations, s.Power, registrations)
	}
}

func TestPower_OnWithoutASavedKeyAsksNothing(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "Screen Off"})
	must(t, os.Remove(h.Path(key)))
	before := h.state().Registrations
	h.on(woken, "tv", "on")
	h.wantNothingAsked(before)
}

func TestPower_OnWithAKeyNotUsedForAWeekAsksNothing(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "Screen Off"})
	weekAgo := time.Now().Add(-8 * 24 * time.Hour)
	must(t, os.Chtimes(h.Path(key), weekAgo, weekAgo))
	before := h.state().Registrations
	h.on(woken, "tv", "on")
	h.wantNothingAsked(before)
}

func TestPower_OnWithAKeyTheTVForgotHangsUp(t *testing.T) {
	// The TV shows its prompt for an unknown key; beam hangs up at once, keeps its key. (Had it
	// waited, the TV's answer, 0.3 s later, would have given it another key, and lit the screen.)
	// Timed from the prompt, so how long beam takes to start isn't counted (the bash beam's, on
	// a loaded machine, can be seconds): beam doesn't wait out its 6 s for an answer
	h := newTV(t)
	h.withMAC()
	h.sim.Set(to{"power": "Screen Off", "forget": true})
	saved := h.read(key)
	prompts := h.state().Prompts
	p := h.with(noWOL).start("tv", "on")
	var prompted time.Time
	h.Until("the TV's prompt", func() bool {
		if h.state().Prompts > prompts {
			prompted = time.Now()
			return true
		}
		return p.Ended()
	})
	p.Wait().Want(0, woken, "")
	if took := time.Since(prompted); !prompted.IsZero() && took >= 4*time.Second {
		t.Errorf("beam tv on took %v after the TV's prompt, want under 4 s", took)
	}
	if s := h.state(); s.Prompts != prompts+1 || h.read(key) != saved || s.Power != "Screen Off" {
		t.Errorf("prompts %d, power %q, key changed: %v; want %d, Screen Off, unchanged", s.Prompts, s.Power,
			h.read(key) != saved, prompts+1)
	}
}

func TestPower_OnDoesntWaitLongForATVThatWontConnect(t *testing.T) {
	// It gives the TV 2 s to connect, then sends the wake packet. Timed from when the TV took
	// the connection it never answers to when beam says it sent the packet: how long beam
	// takes to start isn't counted (the bash beam's, on a loaded machine, can be seconds).
	// Then the Go beam ends at once. The bash beam's end isn't timed: its line in the log is
	// written after the TV's tool has ended, by Python, which loads ssl and urllib for it,
	// and on a loaded machine that took a second (#384); it goes with the bash beam.
	h := newTV(t)
	h.withMAC()
	h.sim.Set(to{"power": "Screen Off", "stall_handshakes": 4})
	p := h.with(noWOL).start("tv", "on")
	var stalled, said time.Time
	// Each looks whether beam has ended before it looks for what it waits for: a beam that has
	// ended has done (and written) all it does, so what came just before its end is seen.
	h.Until("the TV to take the connection", func() bool {
		ended := p.Ended()
		if h.state().Stalled > 0 {
			stalled = time.Now()
			return true
		}
		return ended
	})
	h.Until("beam to say it sent the wake packet", func() bool {
		ended := p.Ended()
		if strings.Contains(p.Out(), woken) {
			said = time.Now()
			return true
		}
		return ended
	})
	p.Wait().Want(0, woken, "")
	ended := time.Since(said)
	if stalled.IsZero() || said.IsZero() {
		t.Fatalf("beam tv on never tried to connect (%v), or ended before it said it woke the TV (%v)",
			!stalled.IsZero(), !said.IsZero())
	}
	if took := said.Sub(stalled); took >= 3*time.Second {
		t.Errorf("beam tv on sent the wake packet %v after the TV took the connection, want under 3 s "+
			"(then it ended %v later)", took, ended)
	}
	if !h.bash && ended >= time.Second {
		t.Errorf("beam tv on ended %v after it said it sent the wake packet, want under 1 s", ended)
	}
}

func TestPower_OnDoesntWaitLongForATVThatWontSay(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "Screen Off", "unanswered": []string{"ssap://com.webos.service.tvpower/power/getPowerState"}})
	if took := h.on(woken, "tv", "on"); took >= 9*time.Second { // 6 s in all, and a bounded hang-up
		t.Errorf("beam tv on took %v, want under 9 s", took)
	}
	h.wantPower("Screen Off")
}
