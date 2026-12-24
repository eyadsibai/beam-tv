//go:build linux || darwin

package lg

// beam vol, mute and unmute.

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestSound_Volume(t *testing.T) {
	h := newTV(t)
	h.Beam("vol").Want(0, "volume:  12 \n", "")
	h.Beam("volume").Want(0, "volume:  12 \n", "")
	h.sim.Set(to{"muted": true})
	h.Beam("vol").Want(0, "volume:  12 (muted)\n", "")
}

func TestSound_SetVolume(t *testing.T) {
	h := newTV(t)
	for _, c := range []struct {
		arg  string
		want int
	}{{"30", 30}, {"150", 100}, {"0", 0}, {"007", 7}, {"٣", 3}} {
		h.Beam("vol", c.arg).Want(0, "", "")
		h.wantVolume(c.want, false)
	}
}

func TestSound_Steps(t *testing.T) {
	h := newTV(t)
	for _, c := range []struct {
		args []string
		want int
	}{{[]string{"vol", "up"}, 13}, {[]string{"vol", "+"}, 14}, {[]string{"volume", "down"}, 13}, {[]string{"vol", "-"}, 12}} {
		h.Beam(c.args...).Want(0, "", "")
		h.wantVolume(c.want, false)
	}
}

func TestSound_ABadLevel(t *testing.T) {
	h := newTV(t)
	// Decimals the seal lets through, above 100 and below: 1.5 reads as an address, 1.0.0.5,
	// which it refuses (0.5 would be 0.0.0.5, which leads nowhere)
	for _, arg := range []string{"loud", "-5", "127.5", "0.5", ""} {
		h.Beam("vol", arg).Want(1, "", "lgtv: usage: rimokon tv vol [N|up|down]\n")
	}
	h.wantVolume(12, false)
}

func TestSound_TheTVOffSaysSoBeforeABadLevel(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "off"})
	h.Beam("vol").WantMatch(1, "", unreachable(h.host))
	h.Beam("vol", "loud").WantMatch(1, "", unreachable(h.host))
}

func TestSound_Refused(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"errors": to{"ssap://audio/setVolume": "401 insufficient permissions"}})
	h.Beam("vol", "20").Want(1, "", "lgtv: vol failed: 401 insufficient permissions\n")
	h.Beam("volume", "20").Want(1, "", "lgtv: vol failed: 401 insufficient permissions\n")
}

func TestSound_MuteAndUnmute(t *testing.T) {
	h := newTV(t)
	h.Beam("mute").Want(0, "", "")
	h.wantMuted(true)
	h.Beam("unmute").Want(0, "", "")
	h.wantMuted(false)
}

func TestSound_MuteRefusedAndTheTVOff(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"errors": to{"ssap://audio/setMute": "401 insufficient permissions"}})
	h.Beam("mute").Want(1, "", "lgtv: mute failed: 401 insufficient permissions\n")
	h.Beam("unmute").Want(1, "", "lgtv: unmute failed: 401 insufficient permissions\n")
	h.sim.Set(to{"power": "off"})
	h.Beam("mute").WantMatch(1, "", unreachable(h.host))
}

// slowMute is a TV that answers setMute at once but takes the change later (#132): delay is
// seconds, or {"on": seconds, "off": seconds}.
func (h *home) slowMute(delay any) { h.sim.Set(to{"mute_delay": delay}) }

func TestSound_UnmuteStraightAfterMuteEndsUnmuted(t *testing.T) {
	// The mute lands late: an unmute sent as soon as the TV answered it would land first
	h := newTV(t)
	h.slowMute(to{"on": 0.8, "off": 0.05})
	h.Beam("mute").Want(0, "", "")
	h.Beam("unmute").Want(0, "", "")
	time.Sleep(time.Second) // anything still on its way has landed
	h.wantMuted(false)
	h.Beam("status").Want(0, status, "")
}

func TestSound_StatusStraightAfterUnmute(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"muted": true})
	h.slowMute(0.5)
	h.Beam("unmute").Want(0, "", "")
	h.Beam("status").Want(0, status, "")
	h.Beam("mute").Want(0, "", "")
	h.Beam("status").Want(0, muted, "")
}

func TestSound_ASlowMuteIsntAskedTwice(t *testing.T) {
	// A second setMute sent while the first was on its way would land after the unmute
	// that follows, and leave the TV muted
	h := newTV(t)
	h.slowMute(to{"on": 2.0, "off": 0.05})
	h.Beam("mute").Want(0, "", "")
	h.Beam("unmute").Want(0, "", "")
	time.Sleep(3 * time.Second)
	h.wantMuted(false)
}

// asked is how many mutes and unmutes have been asked for this TV: the number in
// lg-<host>.want ("<n> <pid> <what>"), which each notes before it waits its turn.
func (h *home) asked() int {
	b, err := os.ReadFile(h.Path("state/beam/lg-" + h.host + ".want"))
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.Fields(string(b) + " 0")[0])
	return n
}

// startAsked starts beam with these arguments, a mute or unmute, and waits until it has
// asked: so the next one started asks after it, however loaded the machine is.
func (h *home) startAsked(args ...string) *contract.Process {
	h.t.Helper()
	before := h.asked()
	p := h.start(args...)
	h.Until("beam "+strings.Join(args, " ")+" to ask", func() bool { return h.asked() > before || p.Ended() })
	if p.Ended() {
		h.t.Fatalf("beam %s ended before it asked: %+v", strings.Join(args, " "), p.Wait())
	}
	return p
}

// signal sends sig to p's process group, and fails the test, saying how and when p ended and
// what it left behind, when p had ended before it. Once, on a loaded runner, all the test said
// was "no such process" (#384).
func (h *home) signal(p *contract.Process, what string, sig syscall.Signal) {
	h.t.Helper()
	before := p.Ended()
	err := syscall.Kill(-p.PID(), sig)
	if h.afterKill != nil {
		h.afterKill()
	}
	// The kill reached it (it was there, or had ended and not been waited for yet). Ended
	// now, it had ended before only for a stop: once stopped, a process can't end by itself,
	// but once continued it may end at once, before this looks (#384)
	if err == nil && !before && (sig == syscall.SIGCONT || !p.Ended()) {
		return
	}
	if err != nil && err != syscall.ESRCH {
		h.t.Fatalf("%s: %v: %v", what, sig, err)
	}
	r := p.Wait()
	how := fmt.Sprintf("exit status %d", r.Code)
	if r.Code < 0 {
		how = "ended by signal " + syscall.Signal(-r.Code).String()
	}
	left := map[string]string{}
	for _, f := range []string{"state/beam/lg-" + h.host + ".want", "state/beam/beam.log"} {
		if b, err := os.ReadFile(h.Path(f)); err == nil {
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			left[f] = strings.Join(lines[max(0, len(lines)-20):], "\n")
		}
	}
	h.t.Fatalf("%s had ended before the test could send it %q: %s, %v after it started\nstdout: %q\nstderr: %q\nleft: %q",
		what, sig.String(), how, p.Lasted(), r.Out, r.Err, left)
}

// signal says a process the signal reached was there, though it ends straight after, before
// signal looks: as unmute does once continued, when a later mute has had its turn (#384).
func TestSignal_AProcessThatEndsOnceTheSignalComes(t *testing.T) {
	h := newTV(t)
	p := h.Script(`trap 'exit 0' CONT; : >ready; while :; do sleep 0.01; done`)
	h.Until("the script to be ready", func() bool { _, err := os.Stat(h.Path("ready")); return err == nil })
	h.afterKill = func() { time.Sleep(300 * time.Millisecond) } // this test's home alone
	h.signal(p, "the script", syscall.SIGCONT)
	p.Wait().Want(0, "", "")
}

// lock holds lg-<host>.lock, as another mute or unmute for this TV does, until unlock.
func (h *home) lock() (unlock func()) { return h.lockIn("state/beam") }

func (h *home) lockIn(state string) (unlock func()) {
	h.t.Helper()
	must(h.t, os.MkdirAll(h.Path(state), 0o700))
	f, err := os.OpenFile(h.Path(state, "lg-"+h.host+".lock"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	must(h.t, err)
	must(h.t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
	return func() { f.Close() }
}

func TestSound_MuteWaitsItsTurn(t *testing.T) {
	// Another mute or unmute for this TV holds lg-<host>.lock: this one waits for it
	h := newTV(t)
	unlock := h.lock()
	p := h.startAsked("mute")
	time.Sleep(1500 * time.Millisecond)
	if p.Ended() {
		t.Error("beam mute didn't wait for the lock")
	}
	h.wantMuted(false)
	unlock()
	p.Wait().Want(0, "", "")
	h.wantMuted(true)
}

func TestSound_TheLastOneAskedWins(t *testing.T) {
	// Waiting for the lock, they'd take their turns in any order; the last one asked decides
	// what the TV ends with
	h := newTV(t)
	for range 3 {
		for _, cmds := range [][]string{{"mute", "unmute", "mute"}, {"unmute", "mute", "unmute"}} {
			last := cmds[len(cmds)-1]
			h.sim.Set(to{"muted": last == "unmute"})
			unlock := h.lock()
			var procs []*contract.Process
			for _, cmd := range cmds {
				procs = append(procs, h.startAsked(cmd))
			}
			unlock()
			for _, p := range procs {
				p.Wait().Want(0, "", "")
			}
			if h.state().Muted != (last == "mute") {
				t.Errorf("%s: the TV is muted: %v", strings.Join(cmds, ", "), h.state().Muted)
			}
		}
	}
}

func TestSound_ALaterRequestKilledWhileItWaitsDoesntCount(t *testing.T) {
	// mute waits; unmute asks after it, then is stopped (Ctrl-C, a SIGTERM from a timeout)
	// before its turn: the mute still happens, and the unmute never does
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			h := newTV(t)
			unlock := h.lock()
			a := h.startAsked("mute")
			b := h.startAsked("unmute")
			if sig == syscall.SIGINT {
				b.CtrlC()
			} else {
				b.Signal(sig)
			}
			// The lock is let go while unmute could still be waiting for it, had the signal
			// not ended it at once (it once waited 2 s before ending)
			time.Sleep(300 * time.Millisecond)
			unlock()
			b.Wait()
			a.Wait().Want(0, "", "")
			h.wantMuted(true)
		})
	}
}

func TestSound_AnEarlierOneLeavesTheTVBeOnceTheLaterOneIsGone(t *testing.T) {
	// unmute waits, mute asks after it; mute has its turn first, sends and ends, and only then
	// unmute has its turn: it leaves the TV be (mute marked itself sent). unmute is stopped
	// (SIGSTOP) meanwhile, so the lock goes to mute
	h := newTV(t)
	unlock := h.lock()
	a := h.startAsked("unmute")
	b := h.startAsked("mute")
	h.signal(a, "beam unmute", syscall.SIGSTOP)
	unlock()
	b.Wait().Want(0, "", "")
	h.signal(a, "beam unmute", syscall.SIGCONT)
	a.Wait().Want(0, "", "")
	h.wantMuted(true)
}

func TestSound_MuteAndUnmuteAtOnce(t *testing.T) {
	h := newTV(t)
	h.slowMute(0.3)
	var procs []*contract.Process
	for _, cmd := range []string{"mute", "unmute", "mute", "unmute"} {
		procs = append(procs, h.start(cmd))
	}
	for _, p := range procs { // on a slow computer, one may not hear in time that the TV did it
		p.Wait().WantMatch(0, "", "(lgtv: (un)?mute sent; the TV hasn't confirmed it yet\n)?")
	}
	// Whichever asked last (the file says which) decided, and nothing is on its way
	words := strings.Fields(h.read("state/beam/lg-" + h.host + ".want"))
	if len(words) == 0 {
		t.Fatal("lg-<host>.want is empty")
	}
	last := words[len(words)-1]
	h.Until("the TV to do the last one", func() bool { return h.state().Muted == (last == "mute") })
	h.Beam("status").Want(0, map[bool]string{true: muted, false: status}[last == "mute"], "")
}

func TestSound_ATVThatNeverSaysItTookIt(t *testing.T) {
	h := newTV(t)
	h.slowMute(30)
	p := h.start("mute")
	// The confirmation wait starts after setMute is acknowledged. A PID of zero
	// in the want file marks that acknowledgement, regardless of startup time.
	want := h.Path("state/beam/lg-" + h.host + ".want")
	h.Until("the TV to accept mute", func() bool {
		data, _ := os.ReadFile(want)
		fields := strings.Fields(string(data))
		return len(fields) == 3 && fields[1] == "0" && fields[2] == "mute"
	})
	h.Within(6*time.Second, "beam mute to finish after the TV accepted it", p.Ended)
	p.Wait().Want(0, "", "lgtv: mute sent; the TV hasn't confirmed it yet\n")
	h.wantMuted(false)
}

func TestSound_ATVThatWontSayTheVolume(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"unanswered": []string{"ssap://audio/getVolume"}})
	start := time.Now()
	h.Beam("unmute").Want(0, "", "lgtv: unmute sent; the TV hasn't confirmed it yet\n")
	h.Beam("mute").Want(0, "", "lgtv: mute sent; the TV hasn't confirmed it yet\n")
	h.wantMuted(true)
	if took := time.Since(start); took >= 9*time.Second {
		t.Errorf("beam unmute and mute took %v, want under 9 s", took)
	}
	h.sim.Set(to{"unanswered": []string{}, "errors": to{"ssap://audio/getVolume": "401 insufficient permissions"}})
	h.Beam("unmute").Want(0, "", "lgtv: unmute sent; the TV hasn't confirmed it yet\n")
	h.wantMuted(false)
}
