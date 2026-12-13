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
	"sync/atomic"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/lg"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// command is one command for one TV.
type command struct {
	*beam
	drv  device.Driver
	tv   string // its name ("" with none set up)
	kind string
	spk  *config.Dict // the speaker picked or linked, nil for none: for beam status
}

// voice is how its messages read: as the kind's Python tool said them (voice.go).
func (c *command) voice() voice { return voiceOf(c.kind) }

// report is the one place an error becomes words and an exit code. A TV that can't do
// the command at all (device.ErrUnsupported) gets beam's own line, the same for every
// kind: "beam: the <tv> (<kind>) can't <thing>", exit 2. Anything else, a TV that can't do
// it now (ErrCantDo: no MAC saved yet, say) included, is said in the kind's voice, exit 1:
// "<tool>: <cmd> failed: <why>" when asFailed and the voice words failures so, else
// "<tool>: <why>".
func (c *command) report(w io.Writer, cmd string, err error, asFailed bool) int {
	if errors.Is(err, device.ErrSaid) {
		return 1
	}
	if errors.Is(err, context.Canceled) { // stopped by a signal (untilStopped): nothing to say
		return 130
	}
	if what, ok := unsupported(err); ok {
		return c.cantDoTo(w, what)
	}
	var te *device.ToolError
	if errors.As(err, &te) { // another tool's failure, said in its voice (samsungtv's dlna)
		fmt.Fprintln(w, te)
		return 1
	}
	if asFailed {
		c.voice().failed(w, cmd, err)
	} else {
		c.voice().say(w, err)
	}
	return 1
}

// unsupported is what the TV can't do, from the ErrUnsupported *device.Error in err's
// chain (device.Unsupported's "can't <what>"), however it's wrapped; ok is false when
// there's none.
func unsupported(err error) (what string, ok bool) {
	for err != nil {
		var e *device.Error
		if !errors.As(err, &e) {
			return "", false
		}
		if e.Kind == device.ErrUnsupported {
			return strings.TrimPrefix(e.Msg, "can't "), true
		}
		err = e.Err // an Error of another kind: look under it
	}
	return "", false
}

// say says err in the kind's voice (report): its exit code.
func (c *command) say(err error) int { return c.report(c.stderr, "", err, false) }

// failed says cmd's request failed (report): its exit code.
func (c *command) failed(cmd string, err error) int { return c.report(c.stderr, cmd, err, true) }

// connect opens a session, saying why when it can't: then code is the exit code.
func (c *command) connect(ctx context.Context, stderr io.Writer) (s device.Session, code int) {
	return c.connectBy(ctx, stderr, func(ctx context.Context) (device.Session, error) { return c.drv.Connect(ctx, device.PairIfNeeded) })
}

// connectBy is connect, the session opened by open.
func (c *command) connectBy(ctx context.Context, stderr io.Writer, open func(context.Context) (device.Session, error)) (device.Session, int) {
	if w, ok := c.drv.(device.Prompter); ok {
		w.PromptTo(stderr)
	}
	s, err := open(ctx)
	if err != nil {
		return nil, c.report(stderr, "", err, false)
	}
	return s, 0
}

// statusLines is the TV's part of beam status: what it answered, as lgtv status (and
// samsungtv's and cectv's, with their tv: line) said it, in the kind's voice v.
func statusLines(st device.Status, v voice) string {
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
		fmt.Fprintln(&b, v.volumeLine(st.Volume))
	}
	if p := st.Playing; p != nil {
		fmt.Fprintln(&b, "title:  ", or(p.Title, p.App))
		if p.Channel != "" {
			fmt.Fprintln(&b, "channel:", p.Channel)
		}
		fmt.Fprintln(&b, "state:  ", p.State)
		fmt.Fprintln(&b, "position:", device.Clock(p.Position))
	}
	return b.String()
}

func volumeLine(v device.Volume) string {
	mark := ""
	if v.Muted {
		mark = "(muted)"
	}
	return fmt.Sprint("volume:  ", volumeLevelText(v), " ", mark)
}

// volumeLevelText is the level, "?" when the TV didn't say.
func volumeLevelText(v device.Volume) string {
	if v.Known {
		return fmt.Sprint(v.Level)
	}
	return "?"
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
	open := func(ctx context.Context) (device.Session, error) { return c.drv.Connect(ctx, device.PairIfNeeded) }
	if d, ok := c.drv.(device.StatusConnector); ok {
		open = d.ConnectForStatus
	}
	s, code := c.connectBy(ctx, stderr, open)
	if code != 0 {
		return device.Status{}, false
	}
	defer s.Close()
	st, err := s.Status(ctx)
	io.WriteString(out, statusLines(st, c.voice()))
	if err != nil {
		// A TV that said its power and isn't on (Samsung's standby, cectv) has said so in
		// its power line
		if !errors.Is(err, device.ErrOff) || !st.Answered.Power {
			c.report(stderr, "status", err, true)
		}
		return st, false
	}
	return st, true
}

// status is beam status: the TV, then its sleep timer, then the speaker, asked while the TV
// is. It exits 0 whatever they say.
func (c *command) status(ctx context.Context) int {
	said := c.askSpeaker(ctx)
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
	if spk, ok := speakerOf(c.spk); ok {
		fmt.Fprintln(c.stdout, speakerLine(spk.Kind, <-said))
	}
	return 0
}

// on is beam on: a driver that can wake its TV does; one that can't checks that it
// answers (a Chromecast is on while its TV is), and says so when it doesn't.
func (c *command) on(ctx context.Context) int {
	w, ok := c.drv.(device.Waker)
	if !ok {
		v := c.voice()
		if v.notOn == "" {
			return c.declined()
		}
		s, code := c.connect(ctx, c.stderr)
		if code != 0 {
			fmt.Fprintf(c.stderr, "beam: "+v.notOn+"\n", c.drv.Info().Host)
			return 1
		}
		defer s.Close()
		if err := s.Power(ctx, true); err != nil {
			return c.failed("on", err)
		}
		return 0
	}
	if p, ok := c.drv.(device.Prompter); ok {
		p.PromptTo(c.stderr)
	}
	msg, err := w.Wake(ctx)
	if err != nil {
		return c.say(err)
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
		if w, ok := c.drv.(device.Prompter); ok {
			w.PromptTo(c.stderr)
		}
		msg, err := p.TurnOff(ctx)
		if err != nil {
			return c.failed("off", err)
		}
		if msg != "" {
			fmt.Fprintln(c.stdout, msg)
		}
	} else {
		s, code := c.connect(ctx, c.stderr)
		if code != 0 {
			return code
		}
		err := s.Power(ctx, false)
		s.Close()
		if err != nil {
			return c.failed("off", err)
		}
	}
	if c.tv != "" && os.Getenv("BEAM_SLEEP_FIRING") == "" && c.sleepTimerFor(c.tv) {
		c.python(io.Discard, "sleep.py", "cancel", c.tv)
	}
	return 0
}

// vol is beam vol: the volume, or a new one (N, up or down). lgtv checked its argument
// after connecting, so a TV that's off says so before a bad argument does; a voice with
// argsFirst checks it first. A session that sets its volume a step at a time
// (device.Leveler) says the level it got to.
func (c *command) vol(ctx context.Context, args []string) int {
	v := c.voice()
	if v.badVolume != "" && len(args) > 1 {
		return c.declined() // the tool printed its help for that: the bash beam still runs it
	}
	if len(args) > 0 && v.argsFirst && args[0] != "up" && args[0] != "+" && args[0] != "down" && args[0] != "-" {
		if _, ok := volumeLevel(args[0]); !ok {
			return c.usage(v.usage("vol"))
		}
	}
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	if v.badVolume != "" {
		return c.plainVol(ctx, s, args)
	}
	var err error
	switch {
	case len(args) == 0:
		var vol device.Volume
		if vol, err = s.Volume(ctx); err == nil {
			fmt.Fprintln(c.stdout, v.volume(vol))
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
		if l, ok := s.(device.Leveler); ok {
			if level, err = l.SetLevel(ctx, level); err == nil {
				fmt.Fprintln(c.stdout, level)
			}
		} else {
			err = s.SetVolume(ctx, device.VolumeChange{To: level})
		}
	}
	if err != nil {
		return c.failed("vol", err)
	}
	return 0
}

// plainVol is beam vol in a voice with badVolume (chromecast.py's): N, up or down only
// (checked once connected, as the tool did), and the level printed alone, after a
// change too.
func (c *command) plainVol(ctx context.Context, s device.Session, args []string) int {
	var err error
	if len(args) == 1 {
		switch a := args[0]; a {
		case "up", "down":
			step := 1
			if a == "down" {
				step = -1
			}
			err = s.SetVolume(ctx, device.VolumeChange{Step: step})
		default:
			level, ok := volumeLevel(a)
			if !ok {
				c.voice().say(c.stderr, c.voice().badVolume)
				return 2
			}
			err = s.SetVolume(ctx, device.VolumeChange{To: level})
		}
	}
	var vol device.Volume
	if err == nil {
		vol, err = s.Volume(ctx)
	}
	if err != nil {
		return c.failed("vol", err)
	}
	fmt.Fprintln(c.stdout, vol.Level)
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
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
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
		return c.failed(name, err)
	}
	return 0
}

// pipe is beam pipe, the bar's live connection: commands on stdin, one a line, and what
// changes on the TV on stdout, as JSON lines: the driver's own (Piper), or beam's. A TV that doesn't answer at once is said
// to be off first ({"power": "off"}), before connecting gives up on it. It exits 0 when
// stdin ends, 1 when the TV goes away, and 130 on Ctrl-C.
func (c *command) pipe(ctx context.Context) int {
	if k, ok := c.drv.(device.Knocker); ok && k.Off(ctx) {
		fmt.Fprintln(c.stdout, `{"power": "off"}`)
	}
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	ctx, stop := untilSignal(ctx, os.Interrupt)
	defer stop()
	if p, ok := s.(device.Piper); ok {
		return c.ended(ctx, "pipe", p.Pipe(ctx, os.Stdin, c.stdout))
	}
	if p, ok := s.(device.PowerPoller); ok { // beam's own pipe (pipe.go)
		return c.ended(ctx, "pipe", c.sessionPipe(ctx, s, p, os.Stdin, c.stdout))
	}
	return c.cantDo("run a pipe")
}

// remote is beam remote, the remote in this terminal. Ctrl-C there is a key (quit);
// a SIGINT or SIGTERM from elsewhere puts the terminal back and exits 130.
func (c *command) remote(ctx context.Context) int {
	if r, ok := c.drv.(device.Remoter); ok { // it connects itself
		if w, ok := c.drv.(device.Prompter); ok {
			w.PromptTo(c.stderr)
		}
		ctx, stop := untilSignal(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		return c.ended(ctx, "remote", r.Remote(ctx, os.Stdin, c.stdout))
	}
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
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

// untilStopped is ctx, done at the first signal that would end beam: SIGINT (Ctrl-C),
// SIGTERM or SIGHUP, or once whoever read beam's stdout or stderr has gone, which counts as
// SIGPIPE. caught is that signal's number, 0 while there's been none. As with untilSignal, a
// second one goes to its default handler.
//
// A SIGPIPE itself says nothing: caught, it comes for a write to any pipe, a cec-client
// that has ended included. So it's only kept from killing beam, and the failed write to
// stdout or stderr (readerGone) is what counts.
func (b *beam) untilStopped(ctx context.Context) (context.Context, func(), func() int) {
	var sig atomic.Int32
	ctx, cancel := context.WithCancel(ctx)
	sigs := []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
	pipes := make(chan os.Signal, 1) // never read
	signal.Notify(pipes, syscall.SIGPIPE)
	gone := func() {
		sig.CompareAndSwap(0, int32(syscall.SIGPIPE))
		cancel()
	}
	stdout, stderr := b.stdout, b.stderr
	b.stdout, b.stderr = readerGone{stdout, gone}, readerGone{stderr, gone}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, sigs...)
	go func() {
		select {
		case s := <-ch:
			if n, ok := s.(syscall.Signal); ok {
				sig.CompareAndSwap(0, int32(n))
			}
			signal.Reset(sigs...)
			cancel()
		case <-ctx.Done():
		}
	}()
	stop := func() {
		b.stdout, b.stderr = stdout, stderr
		signal.Stop(ch)
		signal.Stop(pipes)
		cancel()
	}
	return ctx, stop, func() int { return int(sig.Load()) }
}

// readerGone is beam's stdout or stderr, calling gone when a write finds nobody reading it.
type readerGone struct {
	io.Writer
	gone func()
}

func (w readerGone) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if errors.Is(err, syscall.EPIPE) {
		w.gone()
	}
	return n, err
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
		return c.failed(name, err)
	}
	return c.say(err)
}

// cantDo says the TV can't do what was asked, as every driver will: exit 2.
func (c *command) cantDo(what string) int { return c.cantDoTo(c.stderr, what) }

func (c *command) cantDoTo(w io.Writer, what string) int {
	info := c.drv.Info()
	fmt.Fprintf(w, "beam: the %s (%s) can't %s\n", or(info.Name, "TV"), info.Kind, what)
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
