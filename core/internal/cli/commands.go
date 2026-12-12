package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/lg"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// command is one command for one TV.
type command struct {
	*beam
	drv  device.Driver
	tv   string // its name ("" with none set up)
	kind string
}

// voice is how its messages read: as the kind's Python tool said them (voice.go).
func (c *command) voice() voice { return voiceOf(c.kind) }

func (c *command) say(err error) {
	c.voice().say(c.stderr, err)
}

func (c *command) failed(cmd string, err error) {
	c.voice().failed(c.stderr, cmd, err)
}

// connect opens a session, saying why when it can't.
func (c *command) connect(ctx context.Context, stderr io.Writer) (device.Session, bool) {
	if w, ok := c.drv.(device.Prompter); ok {
		w.PromptTo(stderr)
	}
	s, err := c.drv.Connect(ctx, device.PairIfNeeded)
	if err != nil {
		c.voice().say(stderr, err)
		return nil, false
	}
	return s, true
}

// statusLines is the TV's part of beam status: what it answered, as lgtv status (and
// samsungtv's, with its tv: line) said it.
func statusLines(st device.Status) string {
	var b strings.Builder
	if st.Name != "" {
		fmt.Fprintln(&b, "tv:     ", st.Name)
	}
	if st.Answered.Power {
		fmt.Fprintln(&b, "power:  ", or(st.Power, "?"))
	}
	if st.Answered.App {
		fmt.Fprintln(&b, "app:    ", or(st.App, "?"))
	}
	if st.Answered.Volume {
		fmt.Fprintln(&b, volumeLine(st.Volume))
	}
	return b.String()
}

func volumeLine(v device.Volume) string {
	level, mark := "?", ""
	if v.Known {
		level = fmt.Sprint(v.Level)
	}
	if v.Muted {
		mark = "(muted)"
	}
	return fmt.Sprint("volume:  ", level, " ", mark)
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// tvStatus asks the TV, and prints its lines to out and what went wrong to stderr; ok is
// false when it didn't answer it all.
func (c *command) tvStatus(ctx context.Context, out, stderr io.Writer) (device.Status, bool) {
	s, ok := c.connect(ctx, stderr)
	if !ok {
		return device.Status{}, false
	}
	defer s.Close()
	st, err := s.Status(ctx)
	io.WriteString(out, statusLines(st))
	if err != nil {
		c.voice().failed(stderr, "status", err)
		return st, false
	}
	return st, true
}

// status is beam status: the TV, then its sleep timer. It exits 0 whatever the TV says.
func (c *command) status(ctx context.Context) int {
	c.tvStatus(ctx, c.stdout, c.stderr)
	if c.sleepTimers() {
		out, _ := c.python(c.stderr, "sleep.py", "status")
		prefix := c.tv + " turns off in "
		for _, line := range strings.SplitAfter(out, "\n") {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				if !strings.HasSuffix(rest, "\n") {
					rest += "\n"
				}
				fmt.Fprint(c.stdout, "sleep:   off in "+rest)
			}
		}
	}
	return 0
}

func (c *command) on(ctx context.Context) int {
	w, ok := c.drv.(device.Waker)
	if !ok {
		return c.declined()
	}
	msg, err := w.Wake(ctx)
	if err != nil {
		c.say(err)
		return 1
	}
	fmt.Fprintln(c.stdout, msg)
	return 0
}

// off turns the TV off, and with it its sleep timer: it has done its job, and mustn't
// turn the TV off again after it's back on. The timer's own beam tv off
// (BEAM_SLEEP_FIRING) leaves the timer to sleep.py. A driver that turns its TV off its
// own way (device.PowerOff) does it without a session.
func (c *command) off(ctx context.Context) int {
	if p, ok := c.drv.(device.PowerOff); ok {
		msg, err := p.TurnOff(ctx)
		if err != nil {
			c.failed("off", err)
			return 1
		}
		if msg != "" {
			fmt.Fprintln(c.stdout, msg)
		}
	} else {
		s, ok := c.connect(ctx, c.stderr)
		if !ok {
			return 1
		}
		err := s.Power(ctx, false)
		s.Close()
		if err != nil {
			c.failed("off", err)
			return 1
		}
	}
	if c.tv != "" && os.Getenv("BEAM_SLEEP_FIRING") == "" && c.sleepTimerFor(c.tv) {
		c.python(io.Discard, "sleep.py", "cancel", c.tv)
	}
	return 0
}

// vol is beam vol: the volume, or a new one (N, up or down). lgtv checked its argument
// after connecting, so a TV that's off says so before a bad argument does.
func (c *command) vol(ctx context.Context, args []string) int {
	s, ok := c.connect(ctx, c.stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	var err error
	switch {
	case len(args) == 0:
		var v device.Volume
		if v, err = s.Volume(ctx); err == nil {
			fmt.Fprintln(c.stdout, volumeLine(v))
		}
	case args[0] == "up" || args[0] == "+":
		err = s.SetVolume(ctx, device.VolumeChange{Step: 1})
	case args[0] == "down" || args[0] == "-":
		err = s.SetVolume(ctx, device.VolumeChange{Step: -1})
	default:
		level, ok := volumeLevel(args[0])
		if !ok {
			return c.usage(c.voice().usage("vol"))
		}
		err = s.SetVolume(ctx, device.VolumeChange{To: level})
	}
	if err != nil {
		c.failed("vol", err)
		return 1
	}
	return 0
}

// volumeLevel is max(0, min(100, int(s))) for a string of digits (any script's, as
// Python's isdigit), false for anything else.
func volumeLevel(s string) (int, bool) {
	if !py.IsDigits(s) {
		return 0, false
	}
	n := 0
	for _, r := range s {
		d := py.DigitValue(r)
		if d < 0 {
			return 0, false
		}
		n = n*10 + d
		if n > 100 {
			return 100, true
		}
	}
	return n, true
}

func (c *command) mute(ctx context.Context, on bool) int {
	s, ok := c.connect(ctx, c.stderr)
	if !ok {
		return 1
	}
	err := s.Mute(ctx, on)
	s.Close()
	name := "mute"
	if !on {
		name = "unmute"
	}
	if errors.Is(err, lg.ErrUnconfirmed) { // sent: say so, as lgtv does, and exit 0
		c.voice().say(c.stderr, name+" "+err.Error())
		return 0
	}
	if err != nil {
		c.failed(name, err)
		return 1
	}
	return 0
}

// pipe is beam pipe, the bar's live connection: commands on stdin, one a line, and what
// changes on the TV on stdout, as JSON lines. A TV that doesn't answer at once is said
// to be off first ({"power": "off"}), before connecting gives up on it. It exits 0 when
// stdin ends, 1 when the TV goes away, and 130 on Ctrl-C.
func (c *command) pipe(ctx context.Context) int {
	if k, ok := c.drv.(device.Knocker); ok && k.Off(ctx) {
		fmt.Fprintln(c.stdout, `{"power": "off"}`)
	}
	s, ok := c.connect(ctx, c.stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	p, ok := s.(device.Piper)
	if !ok {
		return c.cantDo("run a pipe")
	}
	ctx, stop := untilSignal(ctx, os.Interrupt)
	defer stop()
	return c.ended(ctx, "pipe", p.Pipe(ctx, os.Stdin, c.stdout))
}

// remote is beam remote, the remote in this terminal. Ctrl-C there is a key (quit);
// a SIGINT or SIGTERM from elsewhere puts the terminal back and exits 130.
func (c *command) remote(ctx context.Context) int {
	s, ok := c.connect(ctx, c.stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	r, ok := s.(device.Remoter)
	if !ok {
		return c.cantDo("run a remote")
	}
	ctx, stop := untilSignal(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return c.ended(ctx, "remote", r.Remote(ctx, os.Stdin, c.stdout))
}

// untilSignal is ctx, done at the first of these signals. That signal is the last one
// caught: the next goes to its default handler, so a second Ctrl-C ends beam outright
// should the first not have.
func untilSignal(ctx context.Context, sigs ...os.Signal) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, sigs...)
	go func() {
		select {
		case <-ch:
			signal.Reset(sigs...)
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		signal.Stop(ch)
		cancel()
	}
}

// ended is the exit code of a command that runs until it's stopped, saying what went
// wrong: a request the TV refused or didn't answer as "<name> failed: ...".
func (c *command) ended(ctx context.Context, name string, err error) int {
	switch {
	case ctx.Err() != nil:
		return 130
	case err == nil:
		return 0
	case errors.Is(err, device.ErrRefused) || errors.Is(err, device.ErrNoAnswer):
		c.failed(name, err)
	default:
		c.say(err)
	}
	return 1
}

// cantDo says the TV can't do what was asked, as every driver will: exit 2.
func (c *command) cantDo(what string) int {
	info := c.drv.Info()
	fmt.Fprintf(c.stderr, "beam: the %s (%s) can't %s\n", or(info.Name, "TV"), info.Kind, what)
	return 2
}

// ---------- the bash beam's helpers, in .local/share/beam ----------

// share is the bash beam's ../share/beam.
func (c *command) share() string {
	if c.script != "" {
		return filepath.Join(filepath.Dir(c.script), "..", "share", "beam")
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), "..", "share", "beam")
}

// python runs one of the helpers, as `$PYTHON -B $SHARE/<script> args...`, its stderr to
// stderr: its output, and whether it ran and exited 0.
func (c *command) python(stderr io.Writer, script string, args ...string) (string, bool) {
	exe := c.pythonExe
	if exe == "" {
		exe = "python3"
	}
	cmd := exec.Command(exe, append([]string{"-B", filepath.Join(c.share(), script)}, args...)...)
	cmd.Stderr = stderr
	out, err := cmd.Output()
	return string(out), err == nil
}

// sleepDir is where sleep.py keeps its timers (tvcommon.runtime_dir("beam-sleep")), or ""
// when it's somewhere Go doesn't work out (a Mac without XDG_RUNTIME_DIR).
func sleepDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "beam-sleep")
	}
	if runtime.GOOS == "linux" {
		return filepath.Join(fmt.Sprintf("/tmp/beam-sleep-%d", os.Getuid()), "beam-sleep")
	}
	return ""
}

// sleepTimers says whether any TV may have a sleep timer: sleep.py (a Python start) is
// only asked then.
func (c *command) sleepTimers() bool {
	d := sleepDir()
	if d == "" {
		return true
	}
	m, _ := filepath.Glob(filepath.Join(d, "*.json"))
	return len(m) > 0
}

// sleepTimerFor says whether tv may have a sleep timer.
func (c *command) sleepTimerFor(tv string) bool {
	d := sleepDir()
	if d == "" {
		return true
	}
	_, err := os.Stat(filepath.Join(d, tv+".json"))
	return !errors.Is(err, os.ErrNotExist)
}
