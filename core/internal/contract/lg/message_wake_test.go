//go:build linux || darwin

package lg

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const lit = "the screen was off: turned it on\n"

// shown is every message the TV showed, whichever command sent it.
func (h *home) shown() []string {
	s := h.state()
	texts := slices.Clone(s.Toasts)
	for _, a := range s.Alerts {
		texts = append(texts, a.Message)
	}
	return texts
}

// wakes starts a message with --wake to a TV that's off, up to where it turns the TV on.
func (h *home) wakes(args ...string) *contract.Process {
	h.t.Helper()
	power := h.state().Power
	p := h.with(noWOL).Start(args...)
	if slices.Contains(args, "--stdin") {
		p.Write("hello\n")
	}
	p.CloseInput()
	h.Until("beam to say it wakes the TV", func() bool { return p.Out() != "" || p.Ended() })
	if p.Out() != waking || len(h.shown()) != 0 || h.state().Power != power {
		h.t.Fatalf("before the TV woke: stdout %q, stderr %q, shown %q", p.Out(), p.Err(), h.shown())
	}
	return p
}

// --wake turns the TV on, waits for it, and shows the message once.
func TestAMessageWithWakeTurnsTheTVOn(t *testing.T) {
	for _, power := range []string{"off", "Active Standby"} {
		for _, args := range [][]string{{"notify", "--wake", "hello"}, {"-t", "living", "notify", "--stdin", "--wake"},
			{"alert", "--wake", "hello"}, {"-t", "living", "alert", "--stdin", "--wake"}} {
			t.Run(power+" "+strings.Join(args, " "), func(t *testing.T) {
				h := newTV(t)
				h.withMAC()
				h.sim.Set(to{"power": power})
				p := h.wakes(args...)
				h.sim.Set(to{"power": "on"}) // the wake packet isn't sent (noWOL): the TV wakes here
				p.Wait().Want(0, waking, "")
				if s := h.shown(); !slices.Equal(s, []string{"hello"}) {
					t.Errorf("shown: %q", s)
				}
			})
		}
	}
}

func TestAMessageWithWakeTurnsThePictureOn(t *testing.T) {
	h := newTV(t) // no MAC address saved: it needs none
	for _, cmd := range []string{"notify", "alert"} {
		h.sim.Set(to{"clear": true, "power": "Screen Off"})
		h.with(noWOL).Beam(cmd, "--wake", "hello").Want(0, lit, "")
		h.wantPower("Active")
		if s := h.shown(); !slices.Equal(s, []string{"hello"}) {
			t.Errorf("%s: shown %q", cmd, s)
		}
	}
}

// A TV that's on isn't woken. The option is one only before "--".
func TestAMessageWithWakeToATVThatsOn(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.with(noWOL).Beam("notify", "hello", "--wake").Want(0, "", "")
	h.with(noWOL).Beam("tv", "notify", "--", "--wake").Want(0, "", "")
	h.with(noWOL).Beam("alert", "--wake", "--", "--wake").Want(0, "", "")
	if s := h.shown(); !slices.Equal(s, []string{"hello", "--wake", "--wake"}) {
		t.Errorf("shown: %q", s)
	}
	h.Beam("notify", "--wake").Want(1, "", notifyUsage)
	h.Beam("alert", "--wake").WantMatch(1, "", "beam: alert text must be one non-blank line .*\n")
	h.Beam("alert", "hello", "--wake").WantMatch(1, "", "beam: usage: rimokon alert .*\n") // as --stdin there
	h.wantNoWake()
}

// wantNoWake: each wake packet leaves a marker, also with noWOL.
func (h *home) wantNoWake() {
	h.t.Helper()
	if markers, err := filepath.Glob(h.Path("state/beam/lg-wake-*")); err != nil || len(markers) != 0 {
		h.t.Errorf("it woke the TV: %v %v", markers, err)
	}
}

// What can't work is said before the TV is turned on.
func TestAMessageWithWakeThatCantBeShown(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "off"})
	const noMAC = "lgtv: the living TV is off or can't be reached, so the message wasn't shown. It can't be turned on: " +
		"no MAC address saved yet; run any rimokon command once while the TV is on\n"
	for _, cmd := range []string{"notify", "alert"} {
		h.with(noWOL).Beam(cmd, "--wake", "hello").Want(3, "", noMAC)
	}
	h.withMAC()
	h.Beam("alert", "--wake", "bad\ntext").WantMatch(1, "", "beam: alert text must be one non-blank line .*\n")
	must(t, os.Remove(h.Path(key)))
	for _, cmd := range []string{"notify", "alert"} {
		h.with(noWOL).Beam(cmd, "--wake", "hello").Want(1, "", notifyPair)
	}
	h.wantNoWake()
	h.wantPower("off")
}

func TestAMessageWithWakeStopped(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.sim.Set(to{"power": "off"})
	p := h.wakes("notify", "--wake", "hello")
	p.CtrlC()
	h.Within(2*time.Second, "it to stop", p.Ended)
	h.sim.Set(to{"power": "on"})
	time.Sleep(4 * time.Second)
	if s := h.shown(); len(s) != 0 {
		t.Errorf("shown after it was stopped: %q", s)
	}
}

// Nor is a TV turned on that has refused the key here, for a message that nobody typed (#884).
func TestAMessageWithWakeAfterARefusedKey(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.sim.Set(to{"forget": true, "pairing": "deny"})
	h.Beam("tv", "key", "UP")
	h.sim.Set(to{"power": "off"})
	for _, cmd := range []string{"notify", "alert"} {
		h.with(noWOL, "BEAM_NO_PAIRING=1").Beam(cmd, "--wake", "hello").Want(1, "", "beam: The TV isn't paired. On the computer, run: rimokon pair\n")
	}
	h.wantNoWake()
}

// A TV that has forgotten this computer is only known to have once it's on and shown the key. It asks
// that once, and the next message neither turns it on nor has it ask, whoever sends it (#884): a
// message doesn't wait for a yes.
func TestAMessageWithWakeToATVThatForgot(t *testing.T) {
	for _, cmd := range []string{"notify", "alert"} {
		t.Run(cmd, func(t *testing.T) {
			h := newTV(t)
			h.withMAC()
			h.sim.Set(to{"forget": true, "pairing": "deny", "power": "off"})
			before := h.state().Prompts
			p := h.wakes(cmd, "--wake", "hello")
			h.sim.Set(to{"power": "on"})
			p.Wait().Want(1, waking, notifyPair)
			if n := h.state().Prompts - before; n != 1 {
				t.Errorf("the first message: the TV asked %d times", n)
			}
			h.sim.Set(to{"power": "off"})
			h.with(noWOL).Beam(cmd, "--wake", "hello").Want(1, "", notifyPair)
			h.sim.Set(to{"power": "on"})
			h.Beam(cmd, "--wake", "hello").Want(1, "", notifyPair)
			h.Beam(cmd, "hello").Want(1, "", notifyPair)
			if n := h.state().Prompts - before; n != 1 {
				t.Errorf("after three more: the TV asked %d times", n)
			}
			if s := h.shown(); len(s) != 0 {
				t.Errorf("shown: %q", s)
			}
			h.sim.Set(to{"pairing": "accept"})
			if r := h.Beam("pair"); r.Code != 0 {
				t.Fatalf("pair: %q", r.Err)
			}
			h.Beam(cmd, "--wake", "hello").Want(0, "", "")
			if s := h.shown(); !slices.Equal(s, []string{"hello"}) {
				t.Errorf("shown once it's paired: %q", s)
			}
		})
	}
}
