//go:build linux || darwin

package screensetup

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
)

// In a terminal, what it offers is done after a yes.

// wantTV fails the test unless the TV's first launch was Moonlight (if launched), and it shows
// app (if one is given).
func (h *home) wantTV(launched bool, app string) {
	h.t.Helper()
	var st struct {
		App      string
		Launches []struct{ ID string }
	}
	h.sim.State(&st)
	if launched && (len(st.Launches) == 0 || st.Launches[0].ID != "com.limelight.webos") {
		h.t.Errorf("the TV's launches: %+v", st.Launches)
	}
	if app != "" && st.App != app {
		h.t.Errorf("the TV shows %q, want %q", st.App, app)
	}
}

func wantEnd(t *testing.T, out, end string) {
	t.Helper()
	if !strings.HasSuffix(out, end) {
		t.Errorf("it ends\n%q\nwant it to end\n%q", out, end)
	}
}

func wantIn(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(out, part) {
			t.Errorf("no %q in\n%q", part, out)
		}
	}
}

func TestAsks_ForTheTestAloneWhenAllIsThere(t *testing.T) {
	h := newHome(t)
	code, out := h.typed([]answer{a(try, "n")}, "setup")
	if want := says(nil) + try + "n\n" + allSet; code != 0 || out != want {
		t.Errorf("exit %d, the terminal shows\n%q\nwant\n%q", code, out, want)
	}
	if acts := h.Acts(); len(acts) > 0 {
		t.Errorf("done on the desktop: %q", acts)
	}
}

func TestAsks_TheTest(t *testing.T) {
	h := newHome(t)
	code, out := h.typed([]answer{a(try, "y"), a(press, "")}, "setup")
	if code != 0 {
		t.Fatalf("exit %d: %q", code, out)
	}
	wantIn(t, out, extended)
	wantEnd(t, out, press+"\n"+off+"  ✓ test: on, then off\n"+allSet)
	h.wantTV(true, "")
	h.Untouched(nil)
}

func TestAsks_ATestThatFails(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.RunFails = true })
	code, out := h.typed([]answer{a(try, "y")}, "setup")
	if code != 1 || strings.Contains(out, press) {
		t.Errorf("exit %d: %q", code, out)
	}
	wantEnd(t, out, "  ✗ test: rimokon screen on failed (see what it said above)  → rimokon screen on, then: rimokon screen "+
		"setup\n"+toFix)
	h.Untouched(nil)
}

func TestAsks_CtrlCInTheTestTurnsItOff(t *testing.T) {
	h := newHome(t)
	code, out := h.typed([]answer{a(try, "y"), key(press, "\x03")}, "setup")
	if code != 130 || !strings.Contains(out, off) || strings.Contains(out, "all set") {
		t.Errorf("exit %d: %q", code, out)
	}
	h.Untouched(nil)
	h.wantTV(false, "netflix")
}

func TestAsks_ASignalInTheTestTurnsItOff(t *testing.T) {
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} { // killed, or its terminal is closed
		t.Run(s.String(), func(t *testing.T) {
			h := newHome(t)
			code, out := h.typed([]answer{a(try, "y"), sig(press, s)}, "setup")
			if code != 128+int(s) || !strings.Contains(out, off) {
				t.Errorf("exit %d: %q", code, out)
			}
			h.Untouched(nil)
		})
	}
}

func TestAsks_CtrlCWhileItStarts(t *testing.T) {
	h := newHome(t)
	h.Hold("systemd-run", "after", 20)
	p := h.Program("beam", "screen", "pair")
	h.Within(60*time.Second, "Sunshine's start", func() bool {
		_, err := os.Stat(filepath.Join(h.Desk, "hanging"))
		return err == nil
	})
	p.SignalGroup(syscall.SIGINT)
	r := p.Wait()
	if r.Code != -int(syscall.SIGINT) || strings.Contains(r.Out, "didn't start") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	h.Untouched(nil)
}

// LG's server takes the Developer Mode question and never answers; Ctrl-C then ends it there,
// with no line about what failed only because of it (that the timer isn't installed, say).
func TestAsks_CtrlCWhileItChecks(t *testing.T) {
	h := newHome(t)
	held, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	p := h.With("LGTV_DEVMODE_URL=http://"+held.Addr().String()).Program("beam", "screen", "setup")
	asked := make(chan net.Conn, 1)
	go func() {
		if c, err := held.Accept(); err == nil {
			asked <- c
		}
	}()
	select {
	case c := <-asked:
		defer c.Close()
	case <-time.After(60 * time.Second):
		t.Fatal("LG's server wasn't asked in 60s")
	}
	p.SignalGroup(syscall.SIGINT)
	before, _, _ := strings.Cut(says(nil), "  ✓ developer mode")
	p.Wait().Want(-int(syscall.SIGINT), before, "\n")
	h.nothingDone()
}

func TestAsks_CtrlCAtAQuestion(t *testing.T) {
	h := newHome(t)
	code, out := h.typed([]answer{key(try, "\x03")}, "setup")
	if acts := h.Acts(); code != 130 || len(acts) > 0 {
		t.Errorf("exit %d, done %q: %q", code, acts, out)
	}
}

func TestAsks_TheRenewalTimerIsTurnedOn(t *testing.T) {
	h := newHome(t)
	enable := "systemctl --user enable --now " + timer
	ask := "turn on the weekly renewal timer (" + enable + ")? [Y/n] "
	h.timer("is-enabled", "disabled\n", "", 1)
	code, out := h.typed([]answer{a(ask, ""), a(try, "n")}, "setup")
	if acts := h.timerActs(); code != 0 || strings.Join(acts, "|") != strings.TrimPrefix(enable, "systemctl ") {
		t.Errorf("exit %d, the timer was asked %q: %q", code, acts, out)
	}
	wantIn(t, out, "  ✓ renewal timer: turned on (to turn it off: systemctl --user disable --now "+timer+")\n")
	h.timer("enable", "", "Failed to connect to bus\n", 1)
	code, out = h.typed([]answer{a(ask, "y")}, "setup")
	if code != 1 {
		t.Errorf("exit %d: %q", code, out)
	}
	wantIn(t, out, "  ✗ renewal timer: couldn't turn it on (Failed to connect to bus)  → "+enable+"\n")
	if err := os.Remove(h.Path("timer-acts")); err != nil {
		t.Fatal(err)
	}
	code, out = h.typed([]answer{a(ask, "no"), a(try, "n")}, "setup")
	if acts := h.timerActs(); code != 0 || len(acts) > 0 {
		t.Errorf("exit %d, the timer was asked %q: %q", code, acts, out)
	}
	wantIn(t, out, "  ! renewal timer: off, "+goneAfter+"  → "+enable+"\n")
}

func TestAsks_TheRenewalTimerIsStarted(t *testing.T) {
	h := newHome(t)
	start := "systemctl --user start " + timer
	ask := "the renewal timer is enabled but stopped; start it (" + start + ")? [Y/n] "
	h.timer("is-active", "", "", 3)
	code, out := h.typed([]answer{a(ask, "y"), a(try, "n")}, "setup")
	if acts := h.timerActs(); code != 0 || strings.Join(acts, "|") != strings.TrimPrefix(start, "systemctl ") {
		t.Errorf("exit %d, the timer was asked %q: %q", code, acts, out)
	}
	wantIn(t, out, "  ✓ renewal timer: started (to stop it: systemctl --user disable --now "+timer+")\n")
	h.timer("start", "no\n", "", 1)
	code, out = h.typed([]answer{a(ask, "y")}, "setup")
	if code != 1 {
		t.Errorf("exit %d: %q", code, out)
	}
	wantIn(t, out, "  ✗ renewal timer: couldn't start it (no)  → "+start+"\n")
}

func TestAsks_ItPairs(t *testing.T) {
	h := newHome(t)
	h.state(false)
	h.sun.Change(func(c *desktop.SunshineConf) { c.Login = nil })
	code, out := h.typed([]answer{a(pairNow, "y"), a("make one now? [Y/n] ", "y"), a("  username [somebody]: ", user),
		a("  password: ", password), a("  the same again: ", password), a("type the PIN shown on the TV: ", pin),
		a(try, "n")}, "setup")
	if code != 0 {
		t.Fatalf("exit %d: %q", code, out)
	}
	wantIn(t, out, "  ✓ paired: just now\n  ✓ sunshine login: made just now\n")
	wantEnd(t, out, allSet)
	if strings.Contains(out, "hasn't connected") || strings.Contains(out, "To check") { // it can't, before it's paired
		t.Errorf("while pairing it says what to check: %q", out)
	}
	if strings.Contains(out, password) {
		t.Errorf("the password is shown: %q", out)
	}
	var got *[2]string
	h.sun.Change(func(c *desktop.SunshineConf) { got = c.Login })
	if got == nil || *got != [2]string{user, password} {
		t.Errorf("Sunshine's login is %v", got)
	}
}

func TestAsks_APairingThatFailsIsStillToDo(t *testing.T) {
	h := newHome(t)
	h.sunshine("", desktop.Certs()[1])
	h.state(true)
	code, out := h.typed([]answer{a(pairNow, "y")}, "setup")
	if reqs := h.sun.Requests(); code != 1 || len(reqs) > 0 {
		t.Errorf("exit %d, Sunshine was sent %v: %q", code, reqs, out)
	}
	wantIn(t, out, "rimokon screen pair: what answers on port ")
	wantEnd(t, out, "\n"+toFix)
}

func TestAsks_ItDoesntPairBeforeTheRestIsThere(t *testing.T) {
	h := newHome(t)
	h.state(true)
	if err := os.Remove(h.Path("bin", "hyprctl")); err != nil {
		t.Fatal(err)
	}
	code, out := h.typed(nil, "setup")
	if code != 1 {
		t.Errorf("exit %d: %q", code, out)
	}
	wantIn(t, out, "  → rimokon screen pair\n    (pair once the steps above are done)\n2 to fix")
}
