package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/sleeptimer"
)

// command is one command for one TV.
type command struct {
	*beam
	drv   device.Driver
	tv    string // its name ("" with none set up)
	kind  string
	spk   *config.Dict // the speaker picked or linked, nil for none: for beam status
	timer bool         // it's a sleep timer turning the TV off (sleep.go)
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
	if errors.Is(err, context.Canceled) { // stopped by a signal (untilSignal): nothing to say
		return 130
	}
	if errors.Is(err, device.ErrNotPaired) && c.byItself {
		fmt.Fprintf(w, "%s: %v\n", naming.Command(), pair.ErrDidntAsk)
		return 1
	}
	if what, ok := unsupported(err); ok {
		return c.cantDoTo(w, what)
	}
	if errors.Is(err, device.ErrNoTV) && c.tv == "" {
		c.noTV(w)
		return 1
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

// noTV says that no TV is set up, and that so there's none by the name asked for.
func (c *command) noTV(w io.Writer) {
	called := ""
	if c.beam != nil && c.wantTV != "" {
		called = "no TV called " + c.wantTV + ": "
	}
	fmt.Fprintf(w, "%s: %sno TV is set up yet; run: rimokon setup\n", naming.Command(), called)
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
	s, err := c.openBy(ctx, stderr, func(ctx context.Context) (device.Session, error) { return c.drv.Connect(ctx, device.PairIfNeeded) })
	if err != nil {
		return nil, c.report(stderr, "", err, false)
	}
	return s, 0
}

// openBy opens the selected session and gives its pairing prompts the command's
// writer. The caller reports its error, retaining the original cause.
func (c *command) openBy(ctx context.Context, stderr io.Writer, open func(context.Context) (device.Session, error)) (device.Session, error) {
	if w, ok := c.drv.(device.Prompter); ok {
		w.PromptTo(stderr)
	}
	return open(ctx)
}

// tvAnswers is what a TV answered, for both forms of beam status, each of which lays it out by itself:
// a part that it answered without saying is "?", and one that it didn't answer is "" or nil.
type tvAnswers struct {
	name, power, app, input string
	volume                  *device.Volume
	playing                 *device.Playing // titled by its app when it has no title
}

func answersOf(st device.Status) tvAnswers {
	a := tvAnswers{name: st.Name, input: st.Input}
	if st.Answered.Power {
		a.power = or(st.Power, "?")
	}
	if st.Answered.App {
		a.app = or(st.App, "?")
	}
	if st.Answered.Volume {
		a.volume = &st.Volume
	}
	if st.Playing != nil {
		p := *st.Playing
		p.Title = or(p.Title, p.App)
		a.playing = &p
	}
	return a
}

// statusLines is the TV's part of beam status: what it answered, as lgtv status (and
// samsungtv's and cectv's, with their tv: line) said it, in the kind's voice v.
func statusLines(st device.Status, v voice) string {
	var b strings.Builder
	a := answersOf(st)
	if a.name != "" {
		fmt.Fprintln(&b, "tv:     ", a.name)
	}
	if a.power != "" {
		fmt.Fprintln(&b, "power:  ", a.power)
	}
	if a.app != "" {
		fmt.Fprintln(&b, "app:    ", a.app)
	}
	if a.input != "" {
		fmt.Fprintln(&b, "input:  ", a.input)
	}
	if a.volume != nil {
		fmt.Fprintln(&b, v.volumeLine(*a.volume))
	} else if v.volumeAlways && a.power != "" {
		fmt.Fprintln(&b, "volume:  ")
	}
	if p := a.playing; p != nil {
		fmt.Fprintln(&b, "title:  ", p.Title)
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
	st, err := c.tvStatusResult(ctx, out, stderr)
	return st, err == nil
}

// tvStatusResult retains the error after reporting it so aggregate status can
// distinguish an unavailable adapter from a TV that did not answer.
func (c *command) tvStatusResult(ctx context.Context, out, stderr io.Writer) (device.Status, error) {
	if c.voice().quietStatus {
		stderr = io.Discard
	}
	open := func(ctx context.Context) (device.Session, error) { return c.drv.Connect(ctx, device.PairIfNeeded) }
	if d, ok := c.drv.(device.StatusConnector); ok {
		open = d.ConnectForStatus
	}
	s, err := c.openBy(ctx, stderr, open)
	if err != nil {
		c.report(stderr, "", err, false)
		return device.Status{}, err
	}
	defer s.Close()
	st, err := s.Status(ctx)
	if endpoint, ok := s.(device.EndpointReporter); ok {
		st.Endpoint = endpoint.ConnectedEndpoint()
	}
	io.WriteString(out, statusLines(st, c.voice()))
	if err != nil {
		// A TV that said its power and isn't on (Samsung's standby, cectv) has said so in
		// its power line
		if !errors.Is(err, device.ErrOff) || !st.Answered.Power {
			c.report(stderr, "status", err, true)
		}
	}
	return st, err
}

// status is beam status: the TV, then its sleep timer, then the speaker, asked while the TV
// is. A busy or stalled HDMI-CEC adapter is an error after the rest is said;
// ordinary TV and speaker failures remain informational.
func (c *command) status(ctx context.Context) int {
	said, _, _ := c.askSpeaker(ctx)
	var err error
	if c.spk == nil || !device.AboutSpeaker(c.spk.Value("kind")).NativeDB || c.tv != "" || config.OtherAddress(config.DefaultKind) != "" {
		_, err = c.tvStatusResult(ctx, c.stdout, c.stderr)
	}
	for _, s := range c.timers(ctx) {
		if s.TV == c.tv {
			fmt.Fprintf(c.stdout, "sleep:   off in %s\n", sleeptimer.Human(s.In))
		}
	}
	now := time.Now()
	if next, there := c.comingUp(c.settings, now)[schedule.Selection{Type: "tv", Name: c.tv}]; there {
		fmt.Fprintf(c.stdout, "next:    %s\n", next.line(now))
	}
	if spk, ok := speakerOf(c.spk); ok {
		fmt.Fprintln(c.stdout, speakerLine(spk.Kind, <-said))
	}
	if c.kind == "cec" && (errors.Is(err, device.ErrBusy) || errors.Is(err, device.ErrAdapterTimeout)) {
		return 1
	}
	return 0
}

// on is beam on: a driver that can wake its TV does; one that can't checks that it
// answers (a Chromecast is on while its TV is), and says so when it doesn't. A kind with no
// words for that can't turn its TV on, and says so.
func (c *command) on(ctx context.Context) int {
	w, ok := c.drv.(device.Waker)
	if !ok {
		v := c.voice()
		if v.notOn == "" {
			return c.cantDo("turn on")
		}
		s, code := c.connect(ctx, c.stderr)
		if code != 0 {
			fmt.Fprintf(c.stderr, naming.Command()+": "+v.notOn+"\n", c.drv.Info().Host)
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
// turn the TV off again after it's back on. When it's the timer that turns it off, one set
// meanwhile stays. A driver that turns its TV off its own way (device.PowerOff) does it
// without a session.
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
	if c.tv != "" && !c.timer {
		sleeptimer.Cancel(ctx, c.tv)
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
		fmt.Fprintln(c.stderr, naming.Command()+": usage: rimokon vol [N|up|down]") // the tool printed its whole help
		return 2
	}
	if v.toolVol && !(len(args) == 0 || len(args) == 1 && py.IsDigits(args[0])) {
		if _, err := dlna.Port(); err != nil {
			v.say(c.stderr, err)
			return 1
		}
		fmt.Fprintln(c.stderr, naming.Command()+": DLNA volume takes a number from 0 to 100")
		return 2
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
		err = c.step(ctx, s, 1)
	case args[0] == "down" || args[0] == "-":
		err = c.step(ctx, s, -1)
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

// louderMost is how much louder presses that waited together make it at most: a finger that kept
// pressing a TV that didn't answer mustn't end in a very loud one.
const louderMost = 10

// step changes the volume by a step (1 or -1), as often as the key was pressed (b.times).
func (c *command) step(ctx context.Context, s device.Session, by int) error {
	times := max(1, c.times)
	if by > 0 {
		times = min(times, louderMost)
	}
	for range times {
		if err := s.SetVolume(ctx, device.VolumeChange{Step: by}); err != nil {
			return err
		}
	}
	return nil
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
			err = c.step(ctx, s, step)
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
	if errors.Is(err, device.ErrUnconfirmed) { // sent: say so, as lgtv does, and exit 0
		c.voice().say(c.stderr, name+" "+err.Error())
		return 0
	}
	if errors.Is(err, device.ErrSuperseded) { // refused, and not tried again: the later one decides
		c.voice().say(c.stderr, name+" "+err.Error())
		return 1
	}
	if err != nil {
		return c.failed(name, err)
	}
	return 0
}

// pipe is beam pipe, the bar's live connection: commands on stdin, one a line, and what
// changes on the TV on stdout, as JSON lines: the driver's own (Piper), or beam's. A TV that doesn't answer at once is said
// to be off first ({"power": "off"}), before connecting gives up on it. It exits 0 when
// stdin ends and 1 when the TV goes away, and ends by the signal on Ctrl-C, a SIGTERM (as the bar
// and the Mac app stop it) or a SIGHUP, with its line in the log.
func (c *command) pipe(ctx context.Context, args []string) int {
	withTarget := slices.Contains(args, "--target")
	wakeReporter, canWake := c.drv.(device.WakeTargetReporter)
	var expectedWake string
	for _, arg := range args {
		if token, ok := strings.CutPrefix(arg, "--wake-target="); ok {
			expectedWake = token
		}
	}
	// Its commands are read from the start, so that it's known how old a key pressed while it connects is
	presses := keypress.New(func(cmd string) { fmt.Fprintf(c.stderr, "%s pipe: %s: %v\n", c.voice().tool, cmd, keypress.ErrLate) })
	out := &lines{w: c.stdout}
	presses.AnswerTo(out)
	given, stop := presses.Lines(os.Stdin)
	defer stop()
	connected := keypress.Opening(presses.In(ctx))
	wakeOnOpen := withTarget && canWake && expectedWake != "" && slices.Contains(args, "--wake-on-open")
	if k, ok := c.drv.(device.Knocker); ok && k.Off(ctx) {
		fmt.Fprintln(c.stdout, `{"power": "off"}`)
		if wakeOnOpen && expectedWake == wakeReporter.WakeTarget("") {
			wakeOnOpen = false // the connection below must not wake it again.
			if w, ok := c.drv.(device.Waker); ok {
				if _, err := w.Wake(ctx); err != nil {
					c.report(c.stderr, "wake", err, true)
				}
			}
		}
	}
	s, code := c.connect(ctx, c.stderr)
	connected()
	if code != 0 {
		return code
	}
	defer s.Close()
	ctx, catching := untilSignal(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer catching.stop()
	var connectedEndpoint string
	if endpoint, ok := s.(device.EndpointReporter); withTarget && ok {
		connectedEndpoint = endpoint.ConnectedEndpoint()
		fmt.Fprintln(c.stdout, py.Dumps(py.NewObject().Set("target", py.NewObject().Set("id", c.tv).Set("endpoint", connectedEndpoint)), false))
	}
	wakeOnOpen = wakeOnOpen && connectedEndpoint != "" && expectedWake == wakeReporter.WakeTarget(connectedEndpoint)
	var err error
	if p, ok := s.(device.OpenWakePiper); wakeOnOpen && ok {
		err = p.PipeWithWakeOnOpen(presses.In(ctx), given, out)
	} else if p, ok := s.(device.Piper); ok {
		err = p.Pipe(presses.In(ctx), given, out)
	} else if p, ok := s.(device.PowerPoller); ok { // beam's own pipe (pipe.go)
		err = c.sessionPipe(presses.In(ctx), s, p, given, out)
	} else {
		return c.cantDo("run a pipe")
	}
	catching.last()
	return c.ended(ctx, "pipe", err)
}

// remote is beam remote, the remote in this terminal. Ctrl-C there is a key (quit);
// a SIGINT, SIGTERM or SIGHUP from elsewhere puts the terminal back, and beam ends by it.
func (c *command) remote(ctx context.Context) int {
	if r, ok := c.drv.(device.Remoter); ok { // it connects itself
		if w, ok := c.drv.(device.Prompter); ok {
			w.PromptTo(c.stderr)
		}
		return c.runRemote(ctx, r)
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
	return c.runRemote(ctx, r)
}

func (c *command) runRemote(ctx context.Context, r device.Remoter) int {
	ctx, catching := untilSignalWithCleanUp(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP) // the terminal
	defer catching.stop()
	err := r.Remote(ctx, os.Stdin, c.stdout)
	catching.last()
	if errors.Is(err, demomode.ErrInterrupted) {
		return 130
	}
	return c.ended(ctx, "remote", err)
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

// untilSignal is ctx, done at the first of these signals, its cause that signal (stopped).
// That signal is the last one caught here: the next goes to its default handler (unless
// something else in beam catches it still), so a second Ctrl-C ends beam outright should the
// first not have. Once the command has ended, and before
// its exit code is decided by whether ctx is done, the caller calls last: a signal caught as
// late as that counts too, and one after it isn't caught. It's for a command with nothing to
// put back once stopped; one with something uses untilSignalWithCleanUp.
func untilSignal(ctx context.Context, sigs ...os.Signal) (context.Context, *catching) {
	return untilSignalThen(ctx, func(reset func()) { reset() }, sigs...)
}

// untilSignalWithCleanUp is untilSignal for a command that has something to put back once
// stopped (a terminal, a window, files): the signals after the first are dropped until last,
// so they wait for that, and beam then ends by the first. One Ctrl-C can come twice (from the
// terminal's process group, and from a parent that passes it on, as the bash beam's
// supervisor does with no terminal), and the second, at SIGINT's default, used to end beam
// before its clean-up (#418). They wait cleanUpGrace at most, though: a clean-up that hangs
// (on a TV that stopped answering, say) can still be ended by the next, as untilSignal's can.
func untilSignalWithCleanUp(ctx context.Context, sigs ...os.Signal) (context.Context, *catching) {
	return untilSignalThen(ctx, holdForCleanUp, sigs...)
}

// holdForCleanUp is untilSignalThen's first for a command with clean-up to do: the next
// signals are dropped for cleanUpGrace, or until last, when it's done.
func holdForCleanUp(reset func()) { time.AfterFunc(cleanUpGrace, reset) }

// cleanUpGrace is how long the signals after the first wait for a clean-up.
var cleanUpGrace = 5 * time.Second

// untilSignalThen is untilSignal, where first is called at the first signal: the next ones are
// dropped until it, or somebody later, calls reset, which stops catching them here. They go
// back to their default handlers then, unless something else still catches them: a command
// with clean-up to do, run by one that ends at the first signal (an HDMI-CEC TV's run
// stoppably), keeps catching through its clean-up all the same. (signal.Reset would have
// ended that too.)
func untilSignalThen(ctx context.Context, first func(reset func()), sigs ...os.Signal) (context.Context, *catching) {
	ctx, cancel := context.WithCancelCause(ctx)
	c := &catching{ch: make(chan os.Signal, 1), cancel: cancel, ended: make(chan struct{}), read: make(chan struct{})}
	catchers.Lock()
	registering()
	notify(c.ch, sigs...)
	catchers.in[c] = true
	catchers.Unlock()
	go func() {
		defer close(c.read)
		select {
		case sig := <-c.ch:
			// Cancelled first: a second one then finds the command already told to stop
			cancel(gotSignal{sig.(syscall.Signal)})
			first(func() { signal.Stop(c.ch) })
		case <-c.ended:
			select {
			case sig := <-c.ch:
				cancel(gotSignal{sig.(syscall.Signal)})
			default:
			}
		}
	}()
	return ctx, c
}

// registering runs while untilSignal takes its signals: tests hold it there, as a loaded
// machine may, to send a signal at that moment.
var registering = func() {}

// catchers are the untilSignals in force: while there's one, the command catches its signals
// itself, and signalled hands the first it gets to them, and leaves them the next. Taking
// signals, giving them back and signalled's choice are made under its lock, so a signal that
// comes meanwhile is either before the catcher (beam ends by it) or the catcher's (it has it,
// sent or handed on), never left to a catcher that didn't get it (#386). A catcher stays in
// until last, its grace for a clean-up over or not: signalled hands on only its first signal,
// which every catcher, taking the same ones, got too, so none is past its grace by then.
var catchers = struct {
	sync.Mutex
	in map[*catching]bool
}{in: map[*catching]bool{}}

// handTo sends sig to each catcher in force, unless it has one waiting already (this very
// signal, which came to it too); held under catchers' lock. Whether any was there.
func handTo(sig os.Signal) bool {
	for c := range catchers.in {
		select {
		case c.ch <- sig:
		default:
		}
	}
	return len(catchers.in) > 0
}

// catching is untilSignal's hold on its signals.
type catching struct {
	ch          chan os.Signal
	cancel      context.CancelCauseFunc
	ended, read chan struct{} // closed: no more will come; all that came has been read
	once        sync.Once
}

// last stops catching the signals. One caught by now has ended the context when it returns.
func (c *catching) last() {
	c.once.Do(func() {
		catchers.Lock()
		signal.Stop(c.ch) // nothing is sent to ch once this returns, nor handed on
		delete(catchers.in, c)
		catchers.Unlock()
		close(c.ended)
	})
	<-c.read
}

// stop is last, and ends the context whether a signal came or not.
func (c *catching) stop() {
	c.last()
	c.cancel(nil)
}

// gone ends the context as a SIGPIPE does: nobody reads beam's output now. It isn't one of
// the signals counted: a Ctrl-C goes to a whole pipeline, so whoever read beam goes by the
// very one that beam is about to get, and that one mustn't end beam before it has put the
// terminal back and stopped cec-client. The one after it does.
func (c *catching) gone() { c.cancel(gotSignal{syscall.SIGPIPE}) }

// gotSignal is why untilSignal's context is done: a signal, not whoever made the context.
type gotSignal struct{ sig syscall.Signal }

func (g gotSignal) Error() string { return "stopped by a signal" }

// stopped is the exit code of a command that ended as ctx was done. When that was a signal
// (untilSignal), beam is to end by it (stoppedBy); by any but SIGPIPE, which a Go program
// can't send itself to the same end, and which a shell doesn't tell from its exit code.
func (b *beam) stopped(ctx context.Context) int {
	var g gotSignal
	switch {
	case !errors.As(context.Cause(ctx), &g):
		return 130
	case g.sig == syscall.SIGPIPE:
		return 128 + int(g.sig)
	}
	return b.stoppedBy(g.sig)
}

// ended is the exit code of a command that runs until it's stopped, saying what went
// wrong: a request the TV refused or didn't answer as "<name> failed: ...".
func (c *command) ended(ctx context.Context, name string, err error) int {
	switch {
	case ctx.Err() != nil:
		return c.stopped(ctx)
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
	fmt.Fprintf(w, "%s: the %s (%s) can't %s\n", naming.Command(), or(info.Name, "TV"), info.Kind, what)
	return 2
}
