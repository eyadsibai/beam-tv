//go:build linux

package cec

// The commands that keep going: Ctrl-C in the middle of one, the remote and the pipe.

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/cecclient"
)

// interruption is beam stopped while cec-client hangs.
type interruption struct {
	args []string
	env  string // what has cec-client hang, and any more the stand-in is told
	at   string // the line it's sent then; "": none, it hangs as it starts
	sig  syscall.Signal
	stop func(*contract.Process) // sends it, if not to beam alone
	// In BEAM_IMPL=python the bash beam waits for beam-core here, rather than become it
	bashWaits bool
}

// interrupt checks that beam ends by the signal, as a shell expects of a command (bash then says
// 130 for SIGINT), and stops cec-client as Ctrl-C does.
func (h *home) interrupt(c interruption) *contract.Result {
	h.t.Helper()
	p := h.With(strings.Fields(c.env)...).Start(c.args...)
	p.CloseInput()
	h.Until("cec-client to hang", func() bool {
		return c.at == "" && len(h.runs()) > 0 || slices.Contains(h.sent(), c.at)
	})
	if contract.InGo() || !c.bashWaits {
		// beam has become beam-core, or what runs it: killing beam doesn't leave it behind
		if line, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", p.PID())); !strings.Contains(string(line), "beam-core") {
			h.t.Errorf("beam runs as %q, not beam-core", line)
		}
	}
	// A cec-client that's held isn't in beam's process group, so a terminal's SIGINT reaches beam alone
	if group, err := syscall.Getpgid(h.log()[0].PID); slices.Equal(h.runs()[0], held) && (err != nil || group == p.PID()) {
		h.t.Errorf("cec-client is in process group %d (%v), with beam", group, err)
	}
	if c.stop != nil {
		c.stop(p)
	} else {
		p.Signal(c.sig)
	}
	r := p.Wait()
	if contract.InGo() && r.Code != -int(c.sig) || r.Code == 0 || r.Out != "" {
		h.t.Errorf("it ended with exit %d, stdout %q; want exit %d and nothing", r.Code, r.Out, -int(c.sig))
	}
	if contract.InGo() { // once it had stopped cec-client itself: killed outright, it would write no line
		last := fmt.Sprintf(`exit %d in \S+ .*stopped by a signal\n\z`, 128+int(c.sig))
		if log := h.beamLog(); !regexp.MustCompile(last).MatchString(log) {
			h.t.Errorf("the log says %q, want its end like %s", log, last)
		}
	}
	h.Until("cec-client to be stopped", func() bool { return h.stopped() == 1 })
	h.bashLeaves()
	return r
}

// bashLeaves gives cec-client a moment to go once a signal has ended the bash beam: that can end
// beam-core outright (it may get the signal twice), and then it's the kernel that stops
// cec-client. The Go beam has waited for it by the time it ends.
func (h *home) bashLeaves() {
	h.t.Helper()
	if contract.InGo() && !h.bash {
		return
	}
	h.Until("cec-client to go", func() bool {
		return !slices.ContainsFunc(h.log(), func(e cecclient.Entry) bool { return e.PID != 0 && isStandIn(e.PID) })
	})
}

func TestInterrupted_AKeyTheBusNeverAnswers(t *testing.T) {
	h := newTV(t, "auto")
	// At once, not when it would have given up. A slow computer may hold one up, not three
	var took time.Duration
	for range 3 {
		h.forget()
		var sent time.Time
		h.interrupt(interruption{args: []string{"key", "up"}, env: "CEC_STUB_HANG=tx", at: "tx 40:44:01", sig: syscall.SIGINT,
			stop: func(p *contract.Process) { sent = time.Now(); p.Signal(syscall.SIGINT) }})
		took = time.Since(sent)
		h.wantSent("self", "tx 40:44:01")
		if took < 5*time.Second || !contract.InGo() {
			return
		}
	}
	t.Errorf("it took %v to end, and over 5 s the times before", took)
}

func TestInterrupted_CecClientIsSlowToStop(t *testing.T) {
	// On a busy computer cec-client may note its SIGINT later than the 5 s Beam gives it
	// before it's killed: a test must see how it was stopped all the same
	t.Parallel()
	const heldUp = "CEC_STUB_HELD_UP=6"
	t.Run("a session's end", func(t *testing.T) {
		h := newTV(t, "auto")
		h.With(heldUp).Beam("status").Want(0, on, "")
		h.wantStopped(1)
	})
	t.Run("a single command", func(t *testing.T) {
		newTV(t, "auto").interrupt(interruption{args: []string{"on"}, env: "CEC_STUB_HANG=on " + heldUp, at: "on 0",
			sig: syscall.SIGTERM})
	})
	t.Run("beam adapters", func(t *testing.T) {
		newTV(t, "auto").interrupt(interruption{args: []string{"adapters"}, env: "CEC_STUB_HANG=list " + heldUp,
			sig: syscall.SIGTERM})
	})
}

func TestInterrupted_CtrlCToTheProcessGroup(t *testing.T) {
	if !contract.InGo() {
		t.Skip("without a terminal the bash beam passes beam-core a second SIGINT, which ends it at once")
	}
	h := newTV(t, "auto")
	h.interrupt(interruption{args: []string{"key", "up"}, env: "CEC_STUB_HANG=tx", at: "tx 40:44:01", sig: syscall.SIGINT, stop: (*contract.Process).CtrlC})
	h.wantSent("self", "tx 40:44:01")
}

func TestInterrupted_SigtermAndSighup(t *testing.T) {
	t.Parallel()
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} { // SIGHUP: its terminal was closed
		t.Run(s.String(), func(t *testing.T) {
			h := newTV(t, "auto")
			h.interrupt(interruption{args: []string{"key", "up"}, env: "CEC_STUB_HANG=tx", at: "tx 40:44:01", sig: s})
		})
	}
}

// stuck waits until cec-client has the key, which it never answers.
func (h *home) stuck() {
	h.t.Helper()
	h.Until("cec-client to hang", func() bool { return slices.Contains(h.sent(), "tx 40:44:01") })
}

func TestInterrupted_AScriptStopsToo(t *testing.T) {
	// beam ends by the signal, not only with exit 130, so the script that runs it ends as well
	h := newTV(t, "auto")
	p := h.With("CEC_STUB_HANG=tx").Script(`for i in 1 2 3; do beam key up; echo "went on: $?"; done`)
	h.stuck()
	p.CtrlC()
	if r := p.Wait(); r.Code != -int(syscall.SIGINT) || r.Out != "" {
		t.Errorf("the script ended with exit %d, stdout %q", r.Code, r.Out)
	}
	h.Until("cec-client to be stopped", func() bool { return h.stopped() > 0 })
	h.wantStopped(1)
	h.bashLeaves()
}

// ignoring is beam key up, stuck, with these signals ignored since its start, after it was sent
// one: as nohup ignores SIGHUP, and a script SIGINT for what it runs in the background.
func (h *home) ignoring(s syscall.Signal) *contract.Process {
	h.t.Helper()
	p := h.With("BEAM_TEST_CEC_WAIT=4", "CEC_STUB_HANG=tx").Script(`trap '' INT HUP; exec beam key up`)
	h.stuck()
	if err := syscall.Kill(-p.PID(), s); err != nil {
		h.t.Fatal(err)
	}
	return p
}

func TestInterrupted_SignalsIgnoredSinceTheStart(t *testing.T) {
	t.Parallel()
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGHUP} {
		if s == syscall.SIGHUP && !contract.InGo() {
			continue // TestInterrupted_Today_TheBashBeamEndsByAnIgnoredSighup
		}
		t.Run(s.String(), func(t *testing.T) {
			h := newTV(t, "auto")
			h.ignoring(s).Wait().Want(1, "", "cectv: cec-client didn't answer (tx) within 4s\n")
		})
	}
}

func TestInterrupted_Today_TheBashBeamEndsByAnIgnoredSighup(t *testing.T) {
	// It should go on, as the Go beam does: nohup beam ... is to outlive its terminal
	h := newTV(t, "auto")
	h.Home, h.bash = h.With("BEAM_NO_CORE=1"), true
	h.ignoring(syscall.SIGHUP).Wait().Want(-int(syscall.SIGHUP), "", "")
	h.Until("cec-client to be stopped", func() bool { return h.stopped() > 0 })
	h.wantStopped(1)
	h.bashLeaves()
}

func TestInterrupted_BeamAdapters(t *testing.T) {
	t.Parallel()
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(s.String(), func(t *testing.T) {
			h := newTV(t, "auto")
			r := h.interrupt(interruption{args: []string{"adapters"}, env: "CEC_STUB_HANG=list", sig: s})
			if r.Code != -int(s) { // with BEAM_NO_CORE=1 too: beam becomes beam-core
				t.Errorf("exit %d", r.Code)
			}
		})
	}
}

func TestInterrupted_VolNMidSteps(t *testing.T) {
	h := newTV(t, "auto")
	h.interrupt(interruption{args: []string{"vol", "40"}, env: audio20 + " CEC_STUB_HANG=volup", at: "volup",
		sig: syscall.SIGINT, bashWaits: true})
	h.wantSent("gas", "self", "volup")
}

// A cec-client that ends (no adapter, say) while beam writes to it: the write raises a SIGPIPE,
// as one to a stdout nobody reads does, but only that one is for beam.

func TestClientGone_ItEndsBeforeItReadsItsCommand(t *testing.T) {
	// Single commands (cec-client -s). It may be gone before the command is written or after,
	// so a few times each
	h := newTV(t, "auto")
	h.Stub("cec-client", "exec <&-\necho 'ERROR:   unable to open the device on port auto'\nexit 1")
	for range 8 {
		for _, args := range [][]string{{"on"}, {"off"}, {"tv", "on"}} {
			h.Beam(args...).Want(1, "", noAdapter)
		}
	}
}

func TestClientGone_AHeldOneEndsOnceItsOpen(t *testing.T) {
	// It has closed its stdin before beam writes the first command: every time
	h := newTV(t, "auto")
	h.Stub("cec-client", "exec <&-\necho 'waiting for input'\nsleep 0.3\necho 'ERROR:   the adapter went away'\nexit 1")
	for _, args := range [][]string{{"vol"}, {"vol", "up"}, {"mute"}, {"key", "up"}} {
		h.Beam(args...).Want(1, "", "cectv: cec-client stopped (ERROR:   the adapter went away)\n")
	}
}

func TestClientGone_NobodyReadsStdout(t *testing.T) {
	// As in beam status | head -1: 128 + SIGPIPE, nothing said, and cec-client stopped as
	// Ctrl-C stops it (not left for the kernel to)
	h := newTV(t, "auto")
	for _, args := range [][]string{{"status"}, {"vol"}, {"adapters"}} {
		if args[0] == "status" && !contract.InGo() {
			continue // TestClientGone_Today_TheBashBeamsStatusGoesOn
		}
		h.forget()
		p := h.With(audio20).Unread(args...)
		p.CloseInput()
		p.Wait().Want(141, "", "")
		if args[0] != "adapters" { // (cec-client -l ends by itself)
			h.wantStopped(1)
		}
	}
}

func TestClientGone_Today_TheBashBeamsStatusGoesOn(t *testing.T) {
	// It should end there with 141, as the Go beam does
	h := newTV(t, "auto")
	p := h.With(audio20, "BEAM_NO_CORE=1").Unread("status")
	p.CloseInput()
	p.Wait().Want(0, "", "")
	h.wantStopped(1)
}

const remoteHelp = "remote: arrows move · Enter OK · Backspace back · h home · u menu · i info · s source\r\n" +
	"        + / - volume · m mute · space play/pause · q quit\r\n"

const up = "\x1b[A" // what the up arrow types

// remote is beam remote, ready for keys.
func (h *home) remote() *contract.Terminal {
	h.t.Helper()
	tm := h.Terminal("remote")
	tm.WaitFor("q quit\r\n")
	tm.WaitRaw()
	return tm
}

// types types a key, once, and waits for cec-client to have been sent n lines in all.
func (h *home) types(tm *contract.Terminal, key string, n int) {
	h.t.Helper()
	tm.Type(key)
	h.Until(fmt.Sprintf("%d lines to be sent, after %q", n, key), func() bool { return len(h.sent()) >= n })
}

func TestRemote_NeedsATerminal(t *testing.T) {
	h := newTV(t, "auto")
	h.Beam("remote").Want(1, "", "cectv: remote needs a terminal\n")
	h.wantUntouched()
}

func TestRemote_KeysFromTheTerminal(t *testing.T) {
	h := newTV(t, "auto")
	tm := h.remote()
	want := keyed("01")
	h.types(tm, up, len(want))
	want = append(want, press("09")...)
	h.types(tm, "h", len(want))
	// Idle for 3 s, it lets the adapter go; the next key opens it again
	h.Within(10*time.Second, "the adapter to be let go", func() bool { return h.stopped() == 1 })
	want = append(append(want, withSelf("volup")...), press("41")...)
	h.types(tm, "+", len(want))
	tm.Type("q")
	tm.WantEnd(0)
	if !strings.HasPrefix(tm.Screen(), remoteHelp) {
		t.Errorf("the terminal shows %q", tm.Screen())
	}
	h.wantSent(want...)
	h.wantRuns(held, held)
	h.wantStopped(2)
}

func TestRemote_ATVSetUpWrongEndsIt(t *testing.T) {
	// A key that can't work as the TV is set up ends the remote with why, the terminal put
	// back; a key the bus fails is said and the remote goes on
	h := newTV(t, "auto addr=20")
	tm := h.remote()
	tm.Type(up)
	tm.WantEnd(1)
	if want := remoteHelp + "\r\ncectv: addr=20 isn't a CEC logical address (0-14; the TV is 0)\r\n"; tm.Screen() != want {
		t.Errorf("the terminal shows %q, want %q", tm.Screen(), want)
	}
	h.wantRuns(held) // opened, then let go
	h.wantSent()
	h.wantStopped(1)
}

func TestRemote_ACecClientThatWontStartDoesntEndIt(t *testing.T) {
	// Installed but not a program the system runs: said at each key, and the remote goes on
	h := newTV(t, "auto")
	h.File("bin/cec-client", "not a program", 0o755)
	tm := h.remote()
	why := "\r\ncan't run cec-client: [Errno 8] Exec format error: '" + h.Path("bin/cec-client") + "'\r\n"
	for n := 1; n <= 2; n++ {
		tm.Type(up)
		tm.WaitFor(strings.Repeat(why, n))
	}
	tm.Type("q")
	tm.WantEnd(0)
	h.wantUntouched()
}

func TestRemote_ItEndsWhenItsInputDoes(t *testing.T) {
	h := newTV(t, "auto")
	tm := h.remote()
	h.types(tm, "h", len(keyed("09")))
	tm.HangUp()
	if r := tm.Wait(); r.Code != 0 {
		t.Errorf("exit %d, want 0", r.Code)
	}
	h.Until("cec-client to be stopped", func() bool { return h.stopped() > 0 })
	h.wantStopped(1)
}

func TestRemote_SigtermPutsTheTerminalBack(t *testing.T) {
	h := newTV(t, "auto")
	tm := h.remote()
	h.types(tm, "h", len(keyed("09")))
	tm.Signal(syscall.SIGTERM)
	tm.WantEnd(-int(syscall.SIGTERM))
	h.Until("cec-client to be stopped", func() bool { return h.stopped() == 1 })
	h.bashLeaves()
}

func TestRemote_ATerminalNobodyReads(t *testing.T) {
	// Neither raw mode nor the end of the remote waits for its output to be read: on macOS a
	// terminal's settings changed with TCSADRAIN do (Linux never waits)
	h := newTV(t, "auto")
	tm := h.UnreadTerminal("remote")
	tm.WaitRaw()
	h.types(tm, "h", len(keyed("09")))
	tm.Type("q")
	tm.WantEnd(0)
}

// What the pipe prints: the TV's power, when it changes, and once that it's ready.
const (
	active  = `{"power": "Active"}` + "\n"
	standby = `{"power": "Standby"}` + "\n"
	ready   = `{"ready": true, "keyboard": false, "info": false}` + "\n" // no TV is documented to act on Info (#305)
)

func TestPipe_LinesInJSONOut(t *testing.T) {
	// text, del and move have nothing to do over HDMI-CEC; a bad key is said, not fatal,
	// and lets the adapter go: the next line opens it again
	h := newTV(t, "auto")
	h.Input("key up\ntext hello\ndel 2\nmove 3 4\nenter\nkey nope\nwake\n").Beam("pipe").Want(0, active+ready,
		"cectv pipe: key: "+strings.TrimPrefix(noKey("nope"), "cectv: "))
	h.wantSent(append(append(withSelf("pow 0"), press("01", "00")...), withSelf("on 0")...)...)
	h.wantRuns(held, held)
	h.wantStopped(2)
}

func TestPipe_ATVInStandby(t *testing.T) {
	h := newTV(t, "auto")
	h.With("CEC_STUB_POWER=standby").Beam("pipe").Want(0, standby+ready, "")
	h.wantSession("pow 0")
}

func TestPipe_LinesItDoesntKnow(t *testing.T) {
	h := newTV(t, "auto")
	h.Input("bogus\nkey\nclick\n").Beam("pipe").Want(0, active+ready, "")
	h.wantSession("pow 0")
}

func TestPipe_NoAdapterEndsIt(t *testing.T) {
	h := newTV(t, "auto")
	h.With(noAdapters).Input("key up\n").Beam("pipe").Want(1, "", noAdapter)
	h.wantSent()
}

func TestPipe_AWakeTheBusNeverAnswers(t *testing.T) {
	// A failed wake lets the adapter go, so a late answer can't be read as the next
	// command's: the key after it opens it again
	h := newTV(t, "auto")
	h.With(impatient, "CEC_STUB_HANG=on").Input("wake\nkey up\n").Beam("pipe").Want(0, active+ready,
		"cectv pipe: wake: cec-client didn't answer (on) within 2s\n")
	h.wantSent(append(withSelf("pow 0", "on 0"), press("01")...)...)
	h.wantRuns(held, held)
	h.wantStopped(2)
}

func TestPipe_TVPipe(t *testing.T) {
	// The bar runs beam tv pipe
	h := newTV(t, "auto")
	h.Input("key up\n").Beam("tv", "pipe").Want(0, active+ready, "")
	h.wantSent(append(withSelf("pow 0"), press("01")...)...)
}

func TestPipe_Busy(t *testing.T) {
	h := newTV(t, "auto")
	h.holdAdapter()
	h.With(impatient).Input("key up\n").Beam("pipe").Want(1, "", busy)
	h.wantUntouched()
}

func TestPipe_AKeyTheBusNeverAnswers(t *testing.T) {
	h := newTV(t, "auto")
	h.With(impatient, "CEC_STUB_HANG=tx").Input("key up\nwake\n").Beam("pipe").Want(0, active+ready,
		"cectv pipe: key: cec-client didn't answer (tx) within 2s\n")
	h.wantSent("pow 0", "self", "tx 40:44:01", "on 0", "self")
	h.wantStopped(2)
}

func TestPipe_ItLetsTheAdapterGoWhenIdle(t *testing.T) {
	// 3 s without a key or a poll (the poll is every 10 s here), it lets the adapter go, so
	// the bar's status gets it; the next key opens it again
	h := newTV(t, "auto")
	p := h.With("BEAM_TEST_CEC_WAIT=10").Start("pipe")
	p.Write("key up\n")
	h.Until("the adapter to be let go", func() bool { return h.stopped() == 1 })
	p.Write("key down\n")
	p.CloseInput()
	p.Wait().Want(0, active+ready, "")
	h.wantSent(append(append(withSelf("pow 0"), press("01")...), keyed("02")...)...)
	h.wantRuns(held, held)
	h.wantStopped(2)
}

func TestPipe_ThePowerPoll(t *testing.T) {
	// Polled every BEAM_TEST_CEC_WAIT: a change is said once
	h := newTV(t, "auto")
	p := h.With(impatient, "CEC_STUB_POWER_AFTER=1:standby").Start("pipe")
	h.Until("the TV to be in standby", func() bool { return strings.Count(p.Out(), "\n") >= 3 })
	p.CloseInput()
	p.Wait().Want(0, active+ready+standby, "")
	if sent := h.sent(); !slices.Equal(sent[:4], withSelf("pow 0", "pow 0")) {
		t.Errorf("cec-client was sent %q first", sent)
	}
	h.wantStopped(1)
}
