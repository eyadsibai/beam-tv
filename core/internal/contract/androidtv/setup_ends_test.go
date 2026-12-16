//go:build linux || darwin

package androidtv

// However beam setup ends while it pairs a TV set up before, that TV's line, the TVs' order and
// the current one stay as they were. (From test_beam_setup.py's AndroidTV.)

import (
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// twice sends sig to beam (to its process group: group), and again 0.3 s later, unless it has
// ended by then, as the Python tests' terminal did.
func twice(tm *contract.Terminal, sig syscall.Signal, group bool) {
	pid := tm.PID()
	if group {
		pid = -pid
	}
	for range 2 {
		if !tm.Ended() {
			syscall.Kill(pid, sig) // (it may end meanwhile)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func TestSetup_OneSetUpBeforeIsKeptHoweverItEnds(t *testing.T) {
	// A signal ends it by that signal, once the settings are back: as a shell says it, 128 + its
	// number (130 for Ctrl-C, 143 for SIGTERM, 129 for SIGHUP)
	for _, c := range []struct {
		name     string
		end      func(*contract.Terminal)
		codes    []int
		stopping bool // says once that it's putting the settings back
	}{
		{"the end of input", func(tm *contract.Terminal) { tm.Type("\x04") }, []int{1}, false},
		{"Ctrl-C", func(tm *contract.Terminal) { tm.CtrlC() }, []int{-int(syscall.SIGINT)}, true},
		{"SIGTERM", func(tm *contract.Terminal) { tm.Signal(syscall.SIGTERM) }, []int{-int(syscall.SIGTERM)}, false},
		{"SIGHUP", func(tm *contract.Terminal) { tm.Signal(syscall.SIGHUP) }, []int{-int(syscall.SIGHUP)}, false},
		// The second one mustn't end it before everything is back as it was
		{"Ctrl-C twice", func(tm *contract.Terminal) { twice(tm, syscall.SIGINT, true) }, []int{-int(syscall.SIGINT)}, true},
		{"SIGTERM twice", func(tm *contract.Terminal) { twice(tm, syscall.SIGTERM, false) }, []int{-int(syscall.SIGTERM)}, true},
		// The end of the input and the signal come together: either may be first
		{"a closed terminal", func(tm *contract.Terminal) { tm.HangUp() }, []int{1, -int(syscall.SIGHUP)}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newSetup(t)
			// The TV is the one saved: its MAC is the one the simulated TV gives (#252)
			h.Config("BEAM_TV=box", `BEAM_TV_attic="androidtv `+h.host+` mac=`+mac+` speaker=den"`, `BEAM_TV_box="dlna 127.0.0.40"`)
			old := h.read(config)
			tm := h.Terminal("setup", h.host)
			tm.WaitFor("code: ")
			c.end(tm)
			r := tm.End()
			ok := false
			for _, code := range c.codes {
				ok = ok || r.Code == code
			}
			if !ok {
				t.Errorf("exit %d, want %v; the terminal shows %q", r.Code, c.codes, tm.Screen())
			}
			if got := h.read(config); got != old {
				t.Errorf("the config is %q, was %q", got, old)
			}
			if n := strings.Count(tm.Screen(), "stopping, and putting your settings back..."); c.stopping && n != 1 {
				t.Errorf("said it's stopping %d times; the terminal shows %q", n, tm.Screen())
			}
		})
	}
}
