//go:build linux || darwin

package contract

import (
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// Terminal is beam in a pseudo-terminal, as `beam remote` runs in one (Home.Terminal). What
// it writes there is read from the start until it ends, as a real terminal does: on macOS a
// program can wait for that when it ends or changes the terminal's settings.
type Terminal struct {
	*Process
	master *os.File // the terminal's own side: the keyboard and the screen
	tty    *os.File // the side the program has
	before syscall.Termios
	screen output
	gone   chan struct{} // closed to have the reading stop
	read   chan struct{} // closed once it has, or the program has ended and all it wrote is in screen
	hangUp sync.Once

	leaderChecksSettings bool // the script's leader reports changes before its terminal can disappear
}

// Terminal starts beam with these arguments in a new terminal.
func (h *Home) Terminal(args ...string) *Terminal {
	h.t.Helper()
	return h.terminal(true, true, beamArgv(h, args))
}

// UnreadTerminal is Terminal, but nobody reads what beam writes there.
func (h *Home) UnreadTerminal(args ...string) *Terminal {
	h.t.Helper()
	return h.terminal(false, true, beamArgv(h, args))
}

// KeysTerminal is Terminal, but beam only reads it: what it writes is in Out and Err.
func (h *Home) KeysTerminal(args ...string) *Terminal {
	h.t.Helper()
	return h.terminal(true, false, beamArgv(h, args))
}

// LeadTerminal is Terminal, with beam the leader of the terminal's session, as a program run
// in a new terminal window is: a Ctrl-C typed reaches it and what it runs, as does
// SignalGroup. Linux only: on macOS a terminal goes when its session's leader ends, with what's
// still unread, and its settings can't be looked at.
func (h *Home) LeadTerminal(args ...string) *Terminal {
	h.t.Helper()
	Need(h.t, runtime.GOOS == "linux", "a terminal beam leads is Linux only")
	cmd := beamArgv(h, args)
	cmd.ctty = true
	return h.terminal(true, true, cmd)
}

// ScriptInTerminal is Script, in a new terminal that's its controlling one, as a loop typed
// at a prompt is: Type("\x03") is a Ctrl-C, which reaches the script and what it runs. Once
// the script has ended, the terminal shows "ended <exit code>" or "ended -<signal>", and Wait
// says 0.
func (h *Home) ScriptInTerminal(script string) *Terminal {
	h.t.Helper()
	os.Remove(h.Path("bin", leaderName))
	h.must(os.Symlink(run.self, h.Path("bin", leaderName)))
	tm := h.terminal(true, true, argv{what: "the script in a terminal", args: []string{h.Path("bin", leaderName), h.Path("bin/bash"), "-c", script}, ctty: true})
	tm.leaderChecksSettings = true
	return tm
}

// OutputTerminal runs a program with stdout on a terminal and stderr in its own pipe.
// Its real exit code is available through End, and Screen holds only its terminal output.
func (h *Home) OutputTerminal(name string, args ...string) *Terminal {
	h.t.Helper()
	cmd := argv{what: strings.Join(append([]string{name}, args...), " "), args: append([]string{h.Path("bin", name)}, args...), separateErr: true}
	return h.terminal(true, true, cmd)
}

// argv is what a terminal runs, and what a test calls it.
type argv struct {
	what        string
	args        []string
	ctty        bool // the terminal is to be its controlling one
	separateErr bool // stderr stays in its own pipe
}

func beamArgv(h *Home, args []string) argv {
	// (by its new name: as beam it would say so on the terminal first)
	return argv{what: "beam " + strings.Join(args, " "), args: append([]string{h.Path("install/bin/rimokon")}, args...)}
}

// terminal starts beam in a terminal: reads is whether what's written there is read, and
// writes whether beam's output goes there.
func (h *Home) terminal(reads, writes bool, cmd argv) *Terminal {
	h.t.Helper()
	master, tty, err := openPTY()
	if err != nil {
		Need(h.t, false, "no pseudo-terminals: "+err.Error())
	}
	tm := &Terminal{master: master, tty: tty, gone: make(chan struct{}), read: make(chan struct{})}
	h.t.Cleanup(func() { tty.Close() })
	tm.before = settings(h.t, tty)
	h.t.Cleanup(tm.HangUp) // the master first: closing the tty waits for its output to be read
	if reads {
		defer func() { go tm.reads() }()
	} else {
		close(tm.read)
	}
	on := files{in: tty, ctty: cmd.ctty}
	if writes {
		on.out = tty
		if !cmd.separateErr {
			on.err = tty
		}
	}
	tm.Process = h.start(cmd.what, cmd.args, on)
	tm.Process.terminalScreen = tm.Screen
	return tm
}

func (tm *Terminal) reads() {
	defer close(tm.read)
	if tm.Process == nil { // it never started
		return
	}
	b := make([]byte, 4096)
	fd := int(tm.master.Fd())
	for {
		select {
		case <-tm.gone:
			return
		default:
		}
		ended := tm.hasEnded() // before the look: what it wrote last is there by then
		ready, err := term.Readable(fd, 100*time.Millisecond)
		switch {
		case err == syscall.EINTR:
		case err != nil || !ready && ended:
			return
		case ready:
			n, err := tm.master.Read(b)
			if err != nil {
				return
			}
			tm.screen.Write(b[:n])
		}
	}
}

// settings is a terminal's, without PENDIN: the kernel's own note that input is waiting
// (macOS sets it), not something a program changes.
func settings(t testing.TB, tty *os.File) syscall.Termios {
	t.Helper()
	s, err := term.Get(tty.Fd())
	if err != nil {
		t.Fatal(err)
	}
	return unpended(*s)
}

func unpended(s syscall.Termios) syscall.Termios {
	s.Lflag &^= syscall.PENDIN
	return s
}

// Screen is all it has written so far.
func (tm *Terminal) Screen() string { return tm.screen.String() }

// WaitFor waits until text has been written, up to 30 s.
func (tm *Terminal) WaitFor(text string) {
	tm.t.Helper()
	if !wait(30*time.Second, func() bool { return strings.Contains(tm.Screen(), text) }) {
		tm.t.Fatalf("waited 30s for %q; the terminal shows %q", text, tm.Screen())
	}
}

// WaitRaw waits until the program reads single keys (raw mode): keys typed before are lost.
func (tm *Terminal) WaitRaw() {
	tm.t.Helper()
	if !wait(30*time.Second, func() bool { return settings(tm.t, tm.tty).Lflag&(syscall.ICANON|syscall.ECHO) == 0 }) {
		tm.t.Fatalf("waited 30s for raw mode; the terminal shows %q", tm.Screen())
	}
}

// Type types keys.
func (tm *Terminal) Type(keys string) {
	tm.t.Helper()
	tm.mayRead(keys)
	if _, err := tm.master.WriteString(keys); err != nil {
		tm.t.Fatal(err)
	}
}

// HangUp takes the terminal away, as closing its window does.
func (tm *Terminal) HangUp() {
	tm.hangUp.Do(func() {
		close(tm.gone)
		<-tm.read
		tm.master.Close()
	})
}

// End waits for it to end, and for all it wrote to be on the screen.
func (tm *Terminal) End() *Result {
	tm.t.Helper()
	r := tm.Wait()
	<-tm.read
	return r
}

// WantEnd waits for the program to end, and fails the test unless it ended with this exit
// code and left the terminal as it found it. A script's terminal (ScriptInTerminal) is gone
// by then on macOS, so its leader says that.
func (tm *Terminal) WantEnd(code int) {
	tm.t.Helper()
	r := tm.End()
	if r.Code != code {
		tm.t.Errorf("%s: exit %d, want %d; the terminal shows %q", tm.what, r.Code, code, tm.Screen())
	}
	if tm.leaderChecksSettings {
		if strings.Contains(tm.Screen(), leftChanged) {
			tm.t.Errorf("%s didn't put the terminal back; the terminal shows %q", tm.what, tm.Screen())
		}
	} else if now := settings(tm.t, tm.tty); now != tm.before {
		tm.t.Errorf("%s didn't put the terminal back: %+v, was %+v", tm.what, now, tm.before)
	}
}
