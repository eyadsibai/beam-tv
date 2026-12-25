//go:build linux || darwin

package contract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// limit is how long a run may take: far longer than any does, so only a stuck one meets it.
const limit = 90 * time.Second

// Process is a beam that's running (Home.Start), or a script that runs it (Home.Script). It
// leads a process group of its own, as a command typed in a terminal does.
type Process struct {
	t        testing.TB
	what     string
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	out, err output
	ended    chan struct{} // closed once it has, and all it wrote is in out and err
	typed    string        // all that Write has sent
	failed   error         // why it has no exit code, then
	// when it started, and when it ended (once ended is closed)
	began, endedAt time.Time

	terminalScreen func() string // the transcript for a terminal, needed if the process hangs
}

// Start starts beam with these arguments. Its stdin stays open: Write to it, or CloseInput.
func (h *Home) Start(args ...string) *Process {
	h.t.Helper()
	return h.start("beam "+strings.Join(args, " "), append([]string{h.Path("install/bin/beam")}, args...), files{})
}

// Script starts a bash script that may run beam by name, as one of the user's would: a
// loop, say, which a Ctrl-C must end.
func (h *Home) Script(script string) *Process {
	h.t.Helper()
	return h.start("the script", []string{h.Path("bin/bash"), "-c", script}, files{})
}

// Program starts one of the home's programs, by its name on the PATH: tv-screen, say, or a
// stand-in. It reads what Input says, and nothing more.
func (h *Home) Program(name string, args ...string) *Process {
	h.t.Helper()
	p := h.start(strings.Join(append([]string{name}, args...), " "), append([]string{h.Path("bin", name)}, args...), files{})
	p.Write(h.input)
	p.CloseInput()
	return p
}

// Run runs one of the home's programs to its end (Program).
func (h *Home) Run(name string, args ...string) *Result {
	h.t.Helper()
	return h.Program(name, args...).Wait()
}

// UnreadProgram is Program, but nobody reads what it writes, to stdout or stderr: as once a
// terminal has gone, or `| head` has its line.
func (h *Home) UnreadProgram(name string, args ...string) *Process {
	h.t.Helper()
	r, w, err := os.Pipe()
	h.must(err)
	defer w.Close()
	h.must(r.Close())
	p := h.start(strings.Join(append([]string{name}, args...), " ")+", unread", append([]string{h.Path("bin", name)}, args...),
		files{out: w, err: w})
	p.CloseInput()
	return p
}

// Unread is Start, but nobody reads what beam writes to stdout, as once `| head -1` has its
// line.
func (h *Home) Unread(args ...string) *Process {
	h.t.Helper()
	r, w, err := os.Pipe()
	h.must(err)
	defer w.Close()
	h.must(r.Close())
	return h.start("beam "+strings.Join(args, " ")+", unread", append([]string{h.Path("install/bin/beam")}, args...), files{out: w})
}

// files are what a program is started on, where it isn't a pipe the test has the other end of.
type files struct {
	in, out, err *os.File
	ctty         bool // in is a terminal, to be the controlling one of a session it leads
}

// start runs argv in the home.
func (h *Home) start(what string, argv []string, on files) *Process {
	h.t.Helper()
	p, err := h.startIfSealed(what, argv, on)
	if err != nil {
		h.t.Fatal(err)
	}
	h.runs.add(p)
	h.t.Cleanup(p.stop)
	return p
}

func (h *Home) startIfSealed(what string, argv []string, on files) (*Process, error) {
	if err := sealed(h.Dir, argv[1:], h.input, h.env, nil); err != nil {
		return nil, fmt.Errorf("%s wasn't run, as it isn't sealed: %w", what, err)
	}
	p := &Process{t: h.t, what: what, ended: make(chan struct{})}
	p.cmd = exec.Command(argv[0], argv[1:]...)
	p.cmd.Dir = h.Dir
	for k, v := range h.env {
		p.cmd.Env = append(p.cmd.Env, k+"="+v)
	}
	// A group, not a session: on macOS the end of a session's leader takes its terminal away,
	// and a test couldn't look at the terminal's settings any more
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if on.ctty { // a session's leader leads its process group too
		p.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	}
	p.cmd.WaitDelay = 10 * time.Second // for what it started and left holding its output
	p.cmd.Stdout, p.cmd.Stderr = &p.out, &p.err
	if on.out != nil {
		p.cmd.Stdout = on.out
	}
	if on.err != nil {
		p.cmd.Stderr = on.err
	}
	if on.in != nil {
		p.cmd.Stdin = on.in
	} else {
		var err error
		if p.stdin, err = p.cmd.StdinPipe(); err != nil {
			return nil, err
		}
	}
	if err := p.cmd.Start(); err != nil {
		return nil, err
	}
	p.began = time.Now()
	run.watchdog.started(p.cmd.Process.Pid)
	go func() {
		if err := p.cmd.Wait(); errors.Is(err, exec.ErrWaitDelay) {
			p.failed = errors.New("it ended, and left something running that holds its output")
		}
		run.watchdog.stopped(p.cmd.Process.Pid)
		p.endedAt = time.Now()
		close(p.ended)
	}()
	return p, nil
}

// Write sends text to its stdin.
func (p *Process) Write(text string) {
	p.t.Helper()
	p.mayRead(text)
	// One that ended without reading it all is no error: what it did with it is the test's to check
	io.WriteString(p.stdin, text)
}

// mayRead fails the test before its program reads a TV's address, though it comes in parts.
func (p *Process) mayRead(text string) {
	p.t.Helper()
	p.typed += text
	if err := ordinary.safeStdin(p.typed); err != nil {
		p.t.Fatalf("%s wasn't sent %q: %v", p.what, text, err)
	}
}

// CloseInput ends its stdin.
func (p *Process) CloseInput() { p.stdin.Close() }

// Out is what it has written to stdout so far, and Err to stderr.
func (p *Process) Out() string { return p.out.String() }
func (p *Process) Err() string { return p.err.String() }

// PID is its process id.
func (p *Process) PID() int { return p.cmd.Process.Pid }

// Signal sends it alone a signal, as `kill` does.
func (p *Process) Signal(s syscall.Signal) {
	p.t.Helper()
	if err := p.cmd.Process.Signal(s); err != nil {
		p.t.Fatalf("%s: %v: %v", p.what, s, err)
	}
}

// CtrlC sends SIGINT to its process group, as a terminal does.
func (p *Process) CtrlC() {
	p.t.Helper()
	if err := p.signalGroup(syscall.SIGINT); err != nil {
		p.t.Fatalf("%s: Ctrl-C: %v", p.what, err)
	}
}

// SignalGroup sends a signal to its process group: all it has started, as a terminal that
// closes does (SIGHUP), or `kill -- -<pid>`.
func (p *Process) SignalGroup(s syscall.Signal) {
	p.t.Helper()
	if err := p.signalGroup(s); err != nil {
		p.t.Fatalf("%s: %v to its group: %v", p.what, s, err)
	}
}

func (p *Process) signalGroup(s syscall.Signal) error {
	if p.hasEnded() { // its number may be another's by now
		return os.ErrProcessDone
	}
	return syscall.Kill(-p.cmd.Process.Pid, s)
}

// Ended is whether it has ended by now.
func (p *Process) Ended() bool { return p.hasEnded() }

// Lasted is how long it ran, from its start to its end; 0 while it runs.
func (p *Process) Lasted() time.Duration {
	if !p.hasEnded() {
		return 0
	}
	return p.endedAt.Sub(p.began)
}

func (p *Process) hasEnded() bool {
	select {
	case <-p.ended:
		return true
	default:
		return false
	}
}

// Wait is how it ended, once it has.
func (p *Process) Wait() *Result {
	p.t.Helper()
	select {
	case <-p.ended:
	case <-time.After(limit):
		p.logTerminalTimeout()
		p.stop()
		p.t.Fatalf("%s: still running after %v; stdout %q, stderr %q", p.what, limit, p.Out(), p.Err())
	}
	if p.failed != nil {
		p.t.Fatalf("%s: %v", p.what, p.failed)
	}
	r := &Result{Code: p.cmd.ProcessState.ExitCode(), Out: p.Out(), Err: p.Err(), t: p.t, what: p.what}
	if ws := p.cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signaled() {
		r.Code = -int(ws.Signal())
	}
	return r
}

func (p *Process) logTerminalTimeout() {
	if p.terminalScreen == nil {
		return
	}
	p.t.Logf("the terminal shows %q", p.terminalScreen())
	group := strconv.Itoa(p.PID())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-ax", "-o", "pid=,ppid=,pgid=,stat=,comm=")
	cmd.WaitDelay = time.Second
	data, err := cmd.Output()
	if err != nil {
		p.t.Logf("couldn't look at the process group %s: %v", group, err)
		return
	}
	var members []string
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) >= 5 && fields[2] == group {
			members = append(members, strings.Join(fields, " "))
		}
	}
	p.t.Logf("processes in group %s (PID PPID PGID STAT COMMAND): %q", group, members)
}

// stop ends it, if it hasn't.
func (p *Process) stop() {
	if p.signalGroup(syscall.SIGKILL) == nil {
		<-p.ended
	}
}

// output is what a process has written, read while it writes.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(b)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

// runs are the programs started in a home, for what a wait that ends in vain says.
type runs struct {
	mu  sync.Mutex
	all []*Process
}

func (r *runs) add(p *Process) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = append(r.all, p)
}

// said is what those still running have written so far.
func (r *runs) said() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var said strings.Builder
	for _, p := range r.all {
		if !p.hasEnded() {
			fmt.Fprintf(&said, "\n%s still runs, after %v; stdout %q, stderr %q", p.what, time.Since(p.began).Round(time.Millisecond), p.Out(), p.Err())
		}
	}
	return said.String()
}
