// Package screen is beam screen: the TV as a wireless second screen. Sunshine streams a
// monitor (a virtual one Hyprland makes, or the one in use) to Moonlight on the TV.
//
// It was the bash tv-screen, and what that left on disk it reads and writes as it did, so
// that either can stop a screen the other started: the files in $XDG_RUNTIME_DIR/tv-screen,
// Sunshine's tv-screen.conf and the systemd user unit tv-sunshine.
//
// Every program it runs is behind a small interface (programs.go has the real ones), and so
// is the TV (tv.go). Whatever changes the desktop before the screen is on goes on a list of
// what to undo (undo.go) as it starts, and a failure or a signal runs that list.
package screen

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/commandlist"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

//go:embed help.txt
var help string

// Monitor is one of Hyprland's, as hyprctl -j monitors has it.
type Monitor struct {
	Name    string  `json:"name"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Refresh float64 `json:"refreshRate"`
	X       int     `json:"x"`
	Y       int     `json:"y"`
	Scale   float64 `json:"scale"`
	Focused bool    `json:"focused"`
}

func (m Monitor) size() string { return fmt.Sprintf("%dx%d", m.Width, m.Height) }

// Compositor is Hyprland.
type Compositor interface {
	Installed() bool
	Answers(ctx context.Context) bool
	// Monitors are those in use, with all the ones that are off too; nil when it doesn't answer
	// (with none there, the list is empty).
	Monitors(ctx context.Context, all bool) []Monitor
	Create(ctx context.Context, name string) // a virtual monitor; it may get another name
	Remove(ctx context.Context, name string)
	// Rule sets a monitor's rule as a hyprlang config has it, RuleLua as a Lua one does:
	// what Hyprland says of it, "ok" when it took it.
	Rule(ctx context.Context, name, mode, pos, scale string) string
	RuleLua(ctx context.Context, name, mode, pos, scale string) string
}

// Services is the systemd user session.
type Services interface {
	Active(ctx context.Context, unit string) bool
	// Gone says whether the unit isn't loaded any more; ok is false when systemd doesn't say.
	Gone(ctx context.Context, unit string) (gone, ok bool)
	Stop(ctx context.Context, unit string)
	ResetFailed(ctx context.Context, unit string)
	Start(ctx context.Context, unit string) error
}

// Sunshine is the program that streams.
type Sunshine interface {
	Installed() bool
	Run(ctx context.Context, unit, conf string) error // in the background, as a service of that name
	Listening(ctx context.Context) bool
	// Busy says which of the ports it needs another program uses, "" when they're free. base
	// is the port its settings name; the others are so far from it.
	Busy(ctx context.Context, base int) string
}

// Sink is one of the sound server's outputs, and Stream something playing on one.
type Sink struct{ Index, Name string }

// Stream is something playing, and the sink it plays on (its index, or its name).
type Stream struct{ ID, Sink string }

// Module is a null sink's module, which unloading it removes.
type Module struct{ ID, Sink string }

// Sound is PipeWire (or PulseAudio).
type Sound interface {
	Up(ctx context.Context) (bool, error)
	DefaultSink(ctx context.Context) (string, error)
	Sinks(ctx context.Context) ([]Sink, error)
	Streams(ctx context.Context) ([]Stream, error)
	NullSinks(ctx context.Context) ([]Module, error)
	SetDefault(ctx context.Context, sink string) error
	Move(ctx context.Context, stream, sink string) error
	Unload(ctx context.Context, module string) error
}

// Options are the settings (TV_SCREEN_*) a screen is started with; the command's own win.
type Options struct{ Mode, Pos, Scale, Audio, Layout string }

// Screen is one beam screen command.
type Screen struct {
	Hypr  Compositor
	Units Services
	Sun   Sunshine
	Sound Sound
	TV    TV                          // nil for a TV Beam can't wake or open Moonlight on
	Web   func(context.Context) error // opens Sunshine's page
	// InTheWay is what's known to keep the TV from reaching Sunshine, each with what to do; nil
	// when it can't be told.
	InTheWay func(context.Context) []string
	// Pairing is an on for a TV that's about to be paired: that it doesn't connect is normal.
	Pairing  bool
	Defaults Options
	ConfDir  string // ~/.config
	Runtime  string // the folder of what off acts on (RuntimeDir)
	Out, Err io.Writer
	// Pace is how long the waits between looks take, as a part of their length (1; less in tests).
	Pace float64
	// Reason is why the command failed, for beam's log; "" when it didn't say.
	Reason string

	stopped []string     // the user's own services this command stopped
	touched bool         // it stopped our Sunshine, or tried
	ran     bool         // it started one, or tried
	lost    bool         // the undo couldn't start the one from before again
	closed  bool         // it closed Moonlight on the TV's screen
	opened  bool         // it asked the TV to open it
	stale   bool         // there was no stream, but an off that the TV didn't answer left its notes
	shown   string       // what the TV showed then, before it opened
	before  string       // the app it showed before the stream
	mine    [2]time.Time // this command's stream (stamp)
	moved   bool         // it moved the sound
	left    string       // the virtual monitor the undo couldn't remove
	mute    bool         // the undo couldn't put the sound back in time
	waited  bool         // it said that it waits for another command: once is enough

	backgroundCloseHandled bool // this command has settled, attempted or deferred the independent close

	waits atomic.Pointer[string] // what's being put back now, for Nudged

	hurry float64 // the lock wait limits, as a part of their length (tests; 0 is all of it)

	// Tests can expire deadlines on fake events instead of wall time.
	testTimeout func(context.Context, time.Duration) (context.Context, context.CancelFunc)
}

const (
	unit      = "tv-sunshine.service"
	streamApp = "Desktop" // the one app Sunshine is given, which Moonlight opens by itself
	monitor   = "TV"      // the virtual monitor
	sunPrefix = "sink-sunshine-"
	lockWait  = 60 * time.Second
	lockQuiet = 2 * time.Second // and what it waits for isn't said so long
)

// userUnits are the user's own Sunshine services, which hold the ports ours needs.
var userUnits = []string{"sunshine.service", "app-dev.lizardbyte.app.Sunshine.service"}

func (s *Screen) file(name string) string { return filepath.Join(s.Runtime, name) }

func (s *Screen) outFile() string     { return s.file("output") }        // the virtual monitor
func (s *Screen) sinkFile() string    { return s.file("prev-sink") }     // where the sound was
func (s *Screen) audioFile() string   { return s.file("audio") }         // tv | local: now, and for the next on
func (s *Screen) appFile() string     { return s.file("tv-app") }        // what the TV showed before Moonlight
func (s *Screen) layoutFile() string  { return s.file("layout") }        // extend | mirror
func (s *Screen) streamFile() string  { return s.file("stream-output") } // the monitor Sunshine captures
func (s *Screen) usersFile() string   { return s.file("user-sunshine") } // the user's services that were stopped
func (s *Screen) runningFile() string { return s.file("sunshine.conf.running") }
func (s *Screen) sunDir() string      { return filepath.Join(s.ConfDir, "sunshine") }
func (s *Screen) sunLog() string      { return filepath.Join(s.sunDir(), "tv-screen.log") } // not the user's own, sunshine.log
func (s *Screen) confFile() string    { return filepath.Join(s.sunDir(), "tv-screen.conf") }

// noted is what's in a file of one line, "" when it isn't there.
func noted(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimRight(string(b), "\n")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// note writes a file of one line.
func note(path, line string) error { return os.WriteFile(path, []byte(line+"\n"), 0o600) }

// failure is an error with what to tell the user; errSaid is one that was said already.
type failure string

func (f failure) Error() string { return string(f) }

func failf(format string, a ...any) error { return failure(fmt.Sprintf(format, a...)) }

var errSaid = errors.New("said already")

func (s *Screen) warn(format string, a ...any) {
	fmt.Fprintf(s.Err, "tv-screen: "+format+"\n", a...)
}

func (s *Screen) say(format string, a ...any) { fmt.Fprintf(s.Out, format+"\n", a...) }

// tell says why a command failed, unless a signal stopped it: that needs no words.
func (s *Screen) tell(ctx context.Context, err error) {
	var f failure
	switch {
	case ctx.Err() != nil || errors.Is(err, errSaid):
	case errors.As(err, &f):
		s.Reason = string(f)
		s.warn("%s", f)
	default:
		s.Reason = err.Error()
		s.warn("%v", err)
	}
}

// pause waits, less long in tests; false when ctx is done.
func (s *Screen) pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(s.paced(d))
	defer t.Stop()
	select {
	case <-t.C:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

func (s *Screen) paced(d time.Duration) time.Duration {
	if s.Pace > 0 {
		return time.Duration(float64(d) * s.Pace)
	}
	return d
}

// Help is what beam screen --help says.
func (s *Screen) Help() { io.WriteString(s.Out, commandlist.Text(help)) }

// Run does beam screen <args> and returns its exit code. A signal is ctx done: a screen
// being started is undone, one being stopped is stopped all the same, and Run returns 1 (the
// caller ends by the signal). setup and pair, but pair --web, are internal/screensetup's.
func (s *Screen) Run(ctx context.Context, args []string) int {
	cmd := "on"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "-h", "--help", "help":
		s.Help()
	case "on":
		err = s.on(ctx, args)
	case "extend", "mirror":
		err = s.on(ctx, append([]string{"--" + cmd}, args...))
	case "--audio", "--no-audio", "--mode", "--pos", "--scale", "--extend", "--mirror":
		err = s.on(ctx, append([]string{cmd}, args...))
	case "off":
		err = s.locked(ctx, func(func()) error { return s.off(ctx) })
	case "toggle":
		err = s.toggle(ctx, args)
	case "audio":
		err = s.audio(ctx, args)
	case "headless":
		err = s.headless(ctx, args)
	case "status":
		if len(args) == 1 {
			switch args[0] {
			case "--active", "--active=extend", "--active=mirror":
				st := s.Now(ctx)
				if ctx.Err() != nil || !st.Active || (args[0] != "--active" && args[0] != "--active="+st.Layout) {
					return 1
				}
				return 0
			}
		}
		err = s.status(ctx, len(args) > 0 && args[0] == "--json")
	case "setup":
		err = failure("usage: tv-screen setup") // (with no arguments it's internal/screensetup's)
	case "pair":
		if len(args) == 0 || args[0] != "--web" {
			err = failure("usage: tv-screen pair [--web]")
			break
		}
		if err = s.Web(ctx); err != nil {
			break
		}
		s.say("opened https://localhost:47990 (accept the self-signed certificate to pair Moonlight)")
	default:
		err = failf("unknown command '%s' (see: tv-screen --help)", cmd)
	}
	if err != nil {
		s.tell(ctx, err)
		return 1
	}
	if ctx.Err() != nil {
		return 1
	}
	return 0
}

// parse reads the options of on (and headless, whose action is the word among them).
func parse(args []string, o Options, headless bool) (Options, string, error) {
	action := "toggle"
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		value := func(into *string, what string) error {
			if len(args) == 0 {
				return failf("%s needs %s", word, what)
			}
			*into, args = args[0], args[1:]
			return nil
		}
		var err error
		switch {
		case word == "--mode":
			err = value(&o.Mode, "WxH@Hz")
		case word == "--pos":
			err = value(&o.Pos, "a position")
		case word == "--scale":
			err = value(&o.Scale, "a number")
		case headless && (word == "on" || word == "off" || word == "toggle"):
			action = word
		case !headless && (word == "--extend" || word == "--mirror"):
			o.Layout = word[2:]
		case !headless && word == "--audio":
			o.Audio = "tv"
		case !headless && word == "--no-audio":
			o.Audio = "local"
		default:
			err = failf("unknown option '%s' (see: tv-screen --help)", word)
		}
		if err != nil {
			return o, action, err
		}
	}
	return o, action, nil
}

// locked runs do alone: no other beam screen that changes anything runs meanwhile. A second
// one waits its turn, then finds what the first left: on, or all undone. do may let go early.
// The lock is on the folder itself, so there's no file for off to leave behind.
func (s *Screen) locked(ctx context.Context, do func(letGo func()) error) error {
	dir, err := os.Open(s.Runtime)
	if err != nil {
		return err
	}
	letGo := sync.OnceFunc(func() { dir.Close() })
	defer letGo()
	began := time.Now()
	for {
		err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return do(letGo)
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return err
		}
		if time.Since(began) > s.limited(lockWait) {
			return failure("another rimokon screen command is still at work; try again in a moment")
		}
		if !s.waited && time.Since(began) > s.limited(lockQuiet) {
			s.waited = true
			s.warn("waiting for another rimokon screen command to finish")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (s *Screen) toggle(ctx context.Context, args []string) error {
	return s.locked(ctx, func(letGo func()) error {
		if s.output(ctx) != "" || s.running(ctx) {
			return s.off(ctx)
		}
		o, _, err := parse(args, s.settings(), false)
		if err != nil {
			return err
		}
		return s.start(ctx, o, letGo)
	})
}

// settings are the defaults, with the sound where beam screen audio last put it.
func (s *Screen) settings() Options {
	o := s.Defaults
	if a := noted(s.audioFile()); a == "tv" || a == "local" {
		o.Audio = a
	}
	return o
}

// ---------- what's there ----------

func (s *Screen) running(ctx context.Context) bool { return s.Units.Active(ctx, unit) }

var logLine = regexp.MustCompile(`(?m)^log_path = (.*)\n`)

// connected says whether Moonlight is: Sunshine starts a new log each run, and its last
// CLIENT line says so.
func (s *Screen) connected(ctx context.Context) bool {
	return s.running(ctx) && s.connectedLog()
}

// connectedLog interprets the log once Sunshine is known to be running.
func (s *Screen) connectedLog() bool {
	log, _ := s.readLog()
	return bytes.LastIndex(log, []byte("CLIENT CONNECTED")) > bytes.LastIndex(log, []byte("CLIENT DISCONNECTED"))
}

// readLog is the running Sunshine's log, and whether it could be read.
func (s *Screen) readLog() (log []byte, ok bool) {
	at := s.sunLog()
	if conf, err := os.ReadFile(s.runningFile()); err == nil { // an earlier Beam's was elsewhere
		if m := logLine.FindSubmatch(conf); m != nil {
			at = string(m[1])
		}
	}
	log, err := os.ReadFile(at)
	return log, err == nil
}

func names(mons []Monitor) []string {
	var n []string
	for _, m := range mons {
		n = append(n, m.Name)
	}
	return n
}

// find is the monitor called name.
func (s *Screen) find(ctx context.Context, name string) (Monitor, bool) {
	for _, m := range s.Hypr.Monitors(ctx, true) {
		if m.Name == name {
			return m, true
		}
	}
	return Monitor{}, false
}

func (s *Screen) sizeOf(ctx context.Context, name string) string {
	if m, ok := s.find(ctx, name); ok {
		return m.size()
	}
	return ""
}

// output is the virtual monitor when it's there: the one noted.
func (s *Screen) output(ctx context.Context) string {
	out, _ := s.look(ctx)
	return out
}

// look is output, and whether Hyprland answered.
func (s *Screen) look(ctx context.Context) (out string, ok bool) {
	mons := s.Hypr.Monitors(ctx, true)
	want, _, _ := s.own()
	if virtual(want) && slices.Contains(names(mons), want) {
		out = want
	}
	return out, mons != nil
}

// virtual says whether a monitor made by beam could have that name: TV, or what an older
// Hyprland calls each one it makes. A real display never has one, whatever the note says. (The
// user's own virtual monitor may, so Beam changes and removes only the one it has a note of.)
func virtual(name string) bool { return name == monitor || strings.HasPrefix(name, "HEADLESS-") }

// reach makes sure Hyprland is there.
func (s *Screen) reach(ctx context.Context) error {
	if !s.Hypr.Installed() {
		return failure("hyprctl not found (needs Hyprland)")
	}
	if !s.Hypr.Answers(ctx) {
		return errNoAnswer
	}
	return nil
}

const errNoAnswer = failure("can't reach Hyprland")

// noAnswer is why Hyprland didn't say: the signal, or it can't be reached.
func noAnswer(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errNoAnswer
}

// Status is what beam screen status --json says.
type Status struct {
	Active    bool   `json:"active"`
	Mode      string `json:"mode"`   // sunshine, headless (the monitor alone) or ""
	Layout    string `json:"layout"` // extend or mirror, while streaming
	Output    string `json:"output"`
	Sunshine  bool   `json:"sunshine"`
	Streaming bool   `json:"streaming"`
	Audio     string `json:"audio"`
}

// Now is how things are.
func (s *Screen) Now(ctx context.Context) Status {
	st := Status{Output: s.output(ctx), Audio: s.audioNow(ctx), Sunshine: s.running(ctx)}
	st.Streaming = st.Sunshine && s.connectedLog()
	switch {
	case st.Sunshine:
		st.Active, st.Mode, st.Layout = true, "sunshine", "extend"
		if exists(s.layoutFile()) {
			st.Layout = noted(s.layoutFile())
		}
		if exists(s.streamFile()) {
			st.Output = noted(s.streamFile())
		}
	case st.Output != "":
		st.Active, st.Mode = true, "headless"
	}
	return st
}

func (s *Screen) status(ctx context.Context, asJSON bool) error {
	st := s.Now(ctx)
	if asJSON {
		e := json.NewEncoder(s.Out)
		e.SetEscapeHTML(false)
		e.SetIndent("", "  ")
		return e.Encode(st)
	}
	switch st.Mode {
	case "":
		s.say("screen:  off")
	case "headless":
		s.say("screen:  virtual monitor %s only (not streaming)", st.Output)
	default:
		what, how := "extra screen "+st.Output, "waiting for Moonlight"
		if st.Layout == "mirror" {
			what = "mirroring " + st.Output
		}
		if st.Streaming {
			how = "streaming"
		}
		s.say("screen:  %s, %s, audio: %s", what, how, st.Audio)
		if since := s.waiting(); !st.Streaming && since >= time.Minute {
			long := "1 minute"
			if m := int(since / time.Minute); m > 1 {
				long = strconv.Itoa(m) + " minutes"
			}
			s.notReached(ctx, "no TV has connected in "+long)
		}
	}
	return nil
}

// waiting is how long Sunshine has run with no TV connecting; 0 once one has, or when that
// can't be told.
func (s *Screen) waiting() time.Duration {
	st, err := os.Stat(s.runningFile())
	if err != nil {
		return 0
	}
	if log, ok := s.readLog(); !ok || bytes.Contains(log, []byte("CLIENT CONNECTED")) {
		return 0
	}
	return time.Since(st.ModTime())
}

// notReached says what keeps the TV out when that's known, else what to check.
func (s *Screen) notReached(ctx context.Context, what string) {
	var why []string
	if s.InTheWay != nil {
		why = s.InTheWay(ctx)
	}
	if ctx.Err() != nil || s.Pairing && len(why) == 0 {
		return
	}
	if s.Pairing {
		what = "the TV can't reach this computer, so it can't pair"
	}
	if len(why) > 0 {
		s.say("%s. What's in the way:", what)
	} else {
		s.say("%s. To check:", what)
		why = []string{
			"Moonlight on the TV: it shows this computer, and not as Offline",
			"the pairing: rimokon screen pair",
			"the firewall: rimokon firewall",
			"a VPN on this computer that takes the home network: rimokon doctor",
		}
	}
	for _, w := range why {
		s.say("  - %s", w)
	}
}

// ---------- the runtime folder ----------

// tmpDir is where the runtime folder goes without XDG_RUNTIME_DIR (a var for tests).
var tmpDir = "/tmp"

// RuntimeDir is the folder of what off acts on (the monitor to remove, the sink and the TV's
// app to go back to), made if it isn't there. It must be this user's alone: without
// XDG_RUNTIME_DIR it's under /tmp, where another user could have made it first.
func RuntimeDir() (string, error) {
	parent := os.Getenv("XDG_RUNTIME_DIR")
	if parent == "" {
		parent = filepath.Join(tmpDir, fmt.Sprintf("tv-screen-%d", os.Getuid()))
		if err := private(parent); err != nil {
			return "", err
		}
	}
	dir := filepath.Join(parent, "tv-screen")
	return dir, private(dir)
}

func private(dir string) error {
	_, err := runtime.PrivateDir(dir)
	var no *runtime.RefusedError
	if err == nil {
		return nil
	}
	why := "it isn't a folder of yours"
	if errors.As(err, &no) && no.Why == "other users can write to it" {
		why = no.Why
	}
	return failf("won't use %s: %s. Remove it, or set XDG_RUNTIME_DIR.", dir, why)
}
