package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// world is a desktop and a TV, all of it pretend: no program is run. Each call that may
// change it is a step, and a test ends the command (a signal) at any of them, or has it fail.
type world struct {
	mons    []Monitor
	units   map[string]bool
	conf    string // what Sunshine runs with
	log     string // its log's path
	confAt  string
	def     string
	sinks   []string
	streams map[string]string
	mods    map[string]string
	app     string // on the TV

	step     int
	steps    []string
	at       int    // the step it's about, 0 for none
	how      string // "before" or "after" (a signal then), "fails" (it does nothing)
	stop     func()
	failures int // how many of the same step fail, from that one on

	stopOn       string        // the step, by name, that how is about
	stuck        bool          // a monitor isn't removed
	late         int           // the new monitor is there only after so many looks
	hung         time.Duration // logical time to the expired deadline
	fakeNow      time.Duration
	mute         bool   // Hyprland doesn't answer any more
	upsetBlind   int    // which look after the step that failed gets no answer
	looks, blind int    // how often the monitors were asked for, and which time there's no answer
	strange      string // what was done to a monitor that's the user's
	opening      func() // runs as Moonlight opens
	closing      func() // and as it's closed
	removing     func() // before a monitor is removed
	asks, stopAt int    // how many questions were asked, and at which one a signal comes

	dead    []string // what never answers, once the command is stopped or a step failed
	upset   bool
	refuses string // the app that the TV won't open
	byHand  bool   // Moonlight opens, and the user is to pick the computer

	makes  []string // what's there once a monitor is asked for (nil: HEADLESS-2, as an older Hyprland does)
	busy   int      // how many looks find a port of Sunshine's in use
	bases  []int    // the ports asked about
	deaf   bool     // the sound server doesn't run
	asleep bool     // the TV is, and it never answers once it was woken
	lua    bool     // Hyprland runs from a Lua config: it takes a rule only as Lua
}

// A fake-world deadline expires only when a fake reports a non-answer, not
// because the scheduler was slow. A nested deadline respects its parent's
// earlier deadline. Advancing logical time also consumes that parent's budget.
type fakeDeadlineKey struct{}

type fakeDeadline struct {
	at     time.Duration
	expire func()
}

// Preserve the error of a real deadline even though the test decides when it
// expires by cancelling with a cause.
type deadlineContext struct{ context.Context }

func (c deadlineContext) Err() error {
	if context.Cause(c.Context) == context.DeadlineExceeded {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

func (w *world) timeout(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	child, cancel := context.WithCancelCause(ctx)
	deadline := &fakeDeadline{at: w.fakeNow + limit, expire: func() { cancel(context.DeadlineExceeded) }}
	// later() deliberately discards cancellation: its nil Done must not retain
	// a deadline merely because the context still carries its values.
	if parent, ok := ctx.Value(fakeDeadlineKey{}).(*fakeDeadline); ok && ctx.Done() != nil && parent.at <= deadline.at {
		deadline = parent
	}
	return deadlineContext{context.WithValue(child, fakeDeadlineKey{}, deadline)}, func() { cancel(context.Canceled) }
}

// hangs advances to the applicable deadline on a configured non-answer.
func (w *world) hangs(ctx context.Context, what string) bool {
	if !w.upset || ctx.Err() != nil || !slices.Contains(w.dead, what) {
		return false
	}
	deadline, ok := ctx.Value(fakeDeadlineKey{}).(*fakeDeadline)
	if !ok {
		panic(what + " never answers without an event-driven deadline")
	}
	w.hung = deadline.at - w.fakeNow
	w.fakeNow = deadline.at
	deadline.expire()
	if ctx.Err() != context.DeadlineExceeded {
		panic(what + " did not see its deadline expire")
	}
	return true
}

// ask is a question, which changes nothing: a signal may come at it.
func (w *world) ask() {
	if w.asks++; w.asks == w.stopAt {
		w.stop()
	}
}

// act does one step, unless it's the one that fails.
func (w *world) act(ctx context.Context, what string, do func()) bool {
	if ctx.Err() != nil { // a program isn't started after the signal
		return false
	}
	if w.hangs(ctx, what) {
		return false
	}
	w.ask()
	if ctx.Err() != nil {
		return false
	}
	w.step++
	w.steps = append(w.steps, what)
	if w.stopOn == what && w.at == 0 {
		w.at = w.step
	}
	if w.step != w.at {
		if w.how == "fails" && w.failures > 0 && w.at != 0 && w.step > w.at && what == w.steps[w.at-1] {
			w.failures--
			return false
		}
		do()
		return true
	}
	w.upset = true
	switch w.how {
	case "before":
		w.stop()
		return false
	case "fails":
		return false
	}
	do()
	if w.how == "after" {
		w.stop()
		return false // it was killed: how it ended isn't known
	}
	return true
}

func (*world) Installed() bool              { return true }
func (*world) Answers(context.Context) bool { return true }
func (w *world) Monitors(ctx context.Context, all bool) []Monitor {
	w.ask()
	if w.hangs(ctx, "monitors") || ctx.Err() != nil {
		return nil
	}
	if w.looks++; w.looks == w.blind || w.mute {
		return nil
	}
	if w.upset && w.upsetBlind > 0 {
		if w.upsetBlind--; w.upsetBlind == 0 {
			return nil
		}
	}
	mons := append([]Monitor{}, w.mons...)
	if len(mons) > 1 && w.late > 0 {
		w.late--
		return mons[:1]
	}
	return mons
}
func (w *world) Create(ctx context.Context, name string) {
	w.act(ctx, "create", func() {
		made := w.makes
		if made == nil {
			made = []string{"HEADLESS-2"}
		}
		for _, n := range made {
			w.mons = append(w.mons, Monitor{Name: n, Width: 1920, Height: 1080, Refresh: 60, X: 2560, Scale: 1})
		}
	})
}
func (w *world) Remove(ctx context.Context, name string) {
	if w.removing != nil {
		w.removing()
	}
	if name != "HEADLESS-2" {
		w.strange = "removed " + name
	}
	w.act(ctx, "remove", func() {
		if w.stuck {
			return
		}
		w.mons = slices.DeleteFunc(w.mons, func(m Monitor) bool { return m.Name == name })
	})
}
func (w *world) Rule(ctx context.Context, name, mode, pos, scale string) (said string) {
	if w.lua {
		return ""
	}
	return w.rule(ctx, name, mode, pos, scale)
}

// rule sets the monitor's mode, position and scale, from a rule as either config has it.
func (w *world) rule(ctx context.Context, name, mode, pos, scale string) (said string) {
	if name != "HEADLESS-2" {
		w.strange = "changed " + name
	}
	if w.mute {
		return ""
	}
	w.act(ctx, "rule", func() {
		for i, m := range w.mons {
			if m.Name != name {
				continue
			}
			fmt.Sscanf(mode, "%dx%d@%g", &m.Width, &m.Height, &m.Refresh)
			fmt.Sscanf(pos, "%dx%d", &m.X, &m.Y)
			m.Scale, _ = strconv.ParseFloat(scale, 64)
			w.mons[i], said = m, "ok"
		}
	})
	return said
}
func (w *world) RuleLua(ctx context.Context, name, mode, pos, scale string) string {
	if !w.lua {
		return ""
	}
	return w.rule(ctx, name, mode, pos, scale)
}

type services struct{ *world }

func (w services) Active(ctx context.Context, unit string) bool {
	w.ask()
	return ctx.Err() == nil && w.units[unit]
}
func (w services) Gone(ctx context.Context, unit string) (gone, ok bool) {
	w.ask()
	_, there := w.units[unit]
	ok = !w.hangs(ctx, "gone") && ctx.Err() == nil
	return ok && !there, ok
}
func (w services) Stop(ctx context.Context, name string) {
	w.act(ctx, "stop "+name, func() {
		if name == unit {
			delete(w.units, name)
		} else if _, there := w.units[name]; there {
			w.units[name] = false
		}
	})
}
func (services) ResetFailed(context.Context, string) {}
func (w services) Start(ctx context.Context, name string) error {
	if !w.act(ctx, "start "+name, func() { w.units[name] = true }) {
		return errors.New("it won't")
	}
	return nil
}

type sunshine struct{ *world }

func (w sunshine) Run(ctx context.Context, name, conf string) error {
	if _, there := w.units[name]; there {
		return errors.New("already loaded")
	}
	if !w.act(ctx, "run", func() {
		b, _ := os.ReadFile(conf)
		w.units[name], w.conf = true, string(b)
		os.WriteFile(w.log, []byte("Info: started\n"), 0o600)
	}) {
		return errors.New("it won't")
	}
	return nil
}
func (w sunshine) Busy(_ context.Context, base int) string {
	w.bases = append(w.bases, base)
	if w.busy == 0 {
		return ""
	}
	w.busy--
	return "port 47990, which Sunshine needs, is in use by a browser"
}
func (w sunshine) Listening(ctx context.Context) bool {
	w.ask()
	return ctx.Err() == nil
}

type sound struct{ *world }

func (w sound) Up(ctx context.Context) (bool, error) {
	up := !w.deaf && !w.hangs(ctx, "sound") && ctx.Err() == nil
	return up, ctx.Err()
}
func (w sound) DefaultSink(ctx context.Context) (string, error) { return w.def, ctx.Err() }
func (w sound) Sinks(ctx context.Context) (l []Sink, err error) {
	for i, s := range w.sinks {
		l = append(l, Sink{strconv.Itoa(50 + i), s})
	}
	return l, ctx.Err()
}
func (w sound) Streams(ctx context.Context) (l []Stream, err error) {
	for _, id := range slices.Sorted(maps.Keys(w.streams)) {
		l = append(l, Stream{id, w.streams[id]})
	}
	return l, ctx.Err()
}
func (w sound) NullSinks(ctx context.Context) (l []Module, err error) {
	for id, s := range w.mods {
		l = append(l, Module{id, s})
	}
	return l, ctx.Err()
}
func (w sound) SetDefault(ctx context.Context, sink string) error {
	if !w.act(ctx, "default", func() { w.def = sink }) {
		return errors.New("it won't")
	}
	return nil
}
func (w sound) Move(ctx context.Context, stream, sink string) error {
	if !w.act(ctx, "move", func() { w.streams[stream] = sink }) {
		return errors.New("it won't")
	}
	return nil
}
func (w sound) Unload(ctx context.Context, module string) error {
	if !w.act(ctx, "unload", func() {
		w.sinks = slices.DeleteFunc(w.sinks, func(s string) bool { return s == w.mods[module] })
		delete(w.mods, module)
	}) {
		return errors.New("it won't")
	}
	return nil
}

type pretendTV struct{ *world }

func (pretendTV) App() string            { return "moonlight" }
func (pretendTV) AtHome(app string) bool { return app == "home" }
func (w pretendTV) Wake(context.Context) { w.upset = w.upset || w.asleep }
func (w pretendTV) Home(ctx context.Context) error {
	if w.hangs(ctx, "home") || ctx.Err() != nil {
		return device.ErrNoAnswer
	}
	w.show("home")
	return nil
}
func (pretendTV) OpensAfresh() bool { return false }
func (w pretendTV) On(ctx context.Context) bool {
	w.ask()
	return !w.hangs(ctx, "on") && ctx.Err() == nil && !w.asleep
}
func (w pretendTV) Foreground(ctx context.Context) string {
	if w.ask(); ctx.Err() != nil {
		return ""
	}
	return w.app
}
func (w pretendTV) Close(ctx context.Context) error {
	if w.closing != nil {
		w.closing()
	}
	return answered(w.act(ctx, "close moonlight", func() {
		if w.app == "moonlight" {
			w.show("home")
		}
	}))
}
func (w pretendTV) Launch(ctx context.Context, app string) error {
	if app == w.refuses {
		return device.ErrCantDo
	}
	return answered(w.act(ctx, "launch "+app, func() { w.show(app) }))
}
func answered(did bool) error {
	if did {
		return nil
	}
	return device.ErrNoAnswer
}
func (w pretendTV) Open(ctx context.Context, host string, app int) (open, into bool, lines []string) {
	if !w.act(ctx, "open moonlight", func() { w.app = "moonlight" }) {
		return false, false, []string{"install it"}
	}
	if w.byHand {
		return true, false, []string{"pick this computer"}
	}
	w.connect()
	if w.opening != nil {
		w.opening()
	}
	return true, true, nil
}

// show puts another app on the TV. Sunshine notices that Moonlight left, and gives the sound back.
func (w *world) show(app string) {
	if w.app = app; app == "moonlight" || !w.units[unit] {
		return
	}
	f, _ := os.OpenFile(w.log, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("CLIENT DISCONNECTED\n")
	f.Close()
	if ours(w.def) {
		w.def = "speakers"
	}
}

func (w *world) connect() {
	if !w.units[unit] {
		return
	}
	f, _ := os.OpenFile(w.log, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("CLIENT CONNECTED\n")
	f.Close()
	if strings.Contains(w.conf, "stream_audio = enabled") {
		if w.def = "sink-sunshine-stereo"; !slices.Contains(w.sinks, w.def) {
			w.sinks, w.mods["9"] = append(w.sinks, w.def), w.def
		}
	}
}

const usersOwn = "sunshine.service"

func newWorld(t *testing.T) (*world, *Screen, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	w := &world{
		mons:  []Monitor{{Name: "eDP-1", Width: 2560, Height: 1600, Refresh: 165, Scale: 1.6, Focused: true}},
		units: map[string]bool{usersOwn: true}, def: "speakers", sinks: []string{"speakers", "hdmi"},
		streams: map[string]string{"41": "speakers", "42": "hdmi"}, mods: map[string]string{}, app: "netflix", stop: func() {},
	}
	conf, run := filepath.Join(dir, "config"), filepath.Join(dir, "run")
	for _, d := range []string{filepath.Join(conf, "sunshine"), run} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(conf, "sunshine", "sunshine_state.json"), []byte(`{"root": {"uniqueid": "X"}}`), 0o600)
	var out bytes.Buffer
	s := &Screen{Hypr: w, Units: services{w}, Sun: sunshine{w}, Sound: sound{w}, TV: pretendTV{w}, ConfDir: conf, Runtime: run,
		Defaults: Options{"3840x2160@60", "2560x0", "2", "tv", "extend"}, Out: &out, Err: &out, Pace: 1e-4}
	w.log = s.sunLog()
	return w, s, &out
}

// again is a Screen for the next command on the same desktop.
func again(s *Screen) *Screen {
	return &Screen{Hypr: s.Hypr, Units: s.Units, Sun: s.Sun, Sound: s.Sound, TV: s.TV, ConfDir: s.ConfDir, Runtime: s.Runtime,
		Defaults: s.Defaults, Out: s.Out, Err: s.Err, Pace: s.Pace}
}

// look is all there is to see: the desktop, the files, and (not the TV) what Sunshine runs.
func look(w *world, s *Screen) string {
	var b strings.Builder
	fmt.Fprintf(&b, "monitors %v\nunits %v\ndefault %s\nsinks %v\nstreams %v\n", w.mons, w.units, w.def, w.sinks, w.streams)
	if w.units[unit] {
		fmt.Fprintf(&b, "runs %s\n", w.conf)
	}
	entries, _ := os.ReadDir(s.Runtime)
	for _, e := range entries {
		text, _ := os.ReadFile(filepath.Join(s.Runtime, e.Name()))
		fmt.Fprintf(&b, "%s: %s", e.Name(), text)
	}
	conf, err := os.ReadFile(s.confFile())
	fmt.Fprintf(&b, "conf %v %s", err == nil, conf)
	return b.String()
}

// Every command that changes the desktop, ended by a signal before and after each of its
// steps, and with each step failing: all is as it was, or the screen is on as asked.
func TestEndedAtEveryStep(t *testing.T) {
	for _, c := range []struct {
		name   string
		before []string // commands run first
		args   []string
		done   string // what it prints once there's nothing to undo any more
	}{
		{"on", nil, []string{"on"}, "TV is an extra screen"},
		{"on without sound", nil, []string{"on", "--no-audio"}, "TV is an extra screen"},
		{"mirror", nil, []string{"mirror"}, "mirroring eDP-1"},
		{"headless", nil, []string{"headless", "on"}, "virtual screen"},
		{"on with the monitor there", []string{"headless on"}, []string{"on", "--mode", "1280x720@60", "--pos", "0x0"}, "TV is an extra screen"},
		{"headless with another mode", []string{"headless on"}, []string{"headless", "on", "--mode", "1280x720@60", "--scale", "1"}, "virtual screen"},
		{"on with other settings", []string{"on"}, []string{"on", "--no-audio", "--mode", "1280x720@60", "--scale", "1"}, "TV is an extra screen"},
		{"from extend to mirror", []string{"on"}, []string{"mirror"}, "mirroring eDP-1"},
		{"from mirror to extend", []string{"mirror"}, []string{"extend"}, "TV is an extra screen"},
		{"sound to the TV", []string{"on --no-audio"}, []string{"audio", "tv"}, ""},
	} {
		for _, how := range []string{"before", "after", "fails"} {
			for at := 1; ; at++ {
				w, s, out := newWorld(t)
				for _, b := range c.before {
					if code := again(s).Run(context.Background(), strings.Fields(b)); code != 0 {
						t.Fatalf("%s: %s: %d %s", c.name, b, code, out)
					}
				}
				was := look(w, s)
				out.Reset()
				ctx, stop := context.WithCancel(context.Background())
				w.step, w.steps, w.at, w.how, w.stop, w.failures = 0, nil, at, how, stop, 0
				code := again(s).Run(ctx, c.args)
				stop()
				if len(w.steps) < at { // it has no more steps
					if code != 0 || at < 2 {
						t.Errorf("%s: exit %d after %d steps: %s", c.name, code, at, out)
					}
					break
				}
				what := fmt.Sprintf("%s, %s step %d (%s)", c.name, how, at, w.steps[at-1])
				said, was, is := out.String(), was, look(w, s)
				if strings.Contains(said, "Moonlight was closed on the TV") { // so the sound is this computer's again
					was = strings.ReplaceAll(was, "default sink-sunshine-stereo", "default speakers")
				}
				if strings.Contains(said, "the screen from before is on again") {
					was = strings.ReplaceAll(was, "42:hdmi", "42:speakers")
					is = strings.ReplaceAll(is, "42:hdmi", "42:speakers")
				}
				if strings.Contains(said, "opening Moonlight on the TV again") && w.app != "moonlight" {
					t.Errorf("%s: the TV shows %s", what, w.app)
				}
				running := w.units[unit]
				done := c.done != "" && strings.Contains(said, c.done) || c.done == "" && slices.Contains(w.steps[:at], "run") &&
					!(w.steps[at-1] == "run")
				switch {
				case done && (c.args[0] == "headless" || running):
				case code == 0 && how == "fails": // a step whose failure doesn't matter
				case is != was:
					t.Errorf("%s: exit %d\n%s\n--- was\n%s\n--- is\n%s", what, code, said, was, is)
				case code == 0:
					t.Errorf("%s: exit 0", what)
				}
				// From wherever it was left, off puts everything back
				w.at, w.how = 0, ""
				if code := again(s).Run(context.Background(), []string{"off"}); code != 0 {
					t.Errorf("%s, then off: exit %d", what, code)
				}
				clean, cs, _ := newWorld(t)
				os.Remove(s.confFile())
				for id := range clean.streams { // off moves all that plays to the restored sink
					clean.streams[id] = clean.def
				}
				if got, want := look(w, s), look(clean, cs); got != want {
					t.Errorf("%s, then off:\n%s\n--- want\n%s", what, got, want)
				}
			}
		}
	}
}

// A program that never answers while the desktop is put back holds the command up for a
// while only. What wasn't put back for it is told, and the next off does it.
func TestNothingAnswersInTheUndo(t *testing.T) {
	const tries = " (rimokon screen off tries again)"
	all := []string{"stop " + unit, "gone", "remove", "monitors", "default", "sound", "start " + usersOwn}
	for _, c := range []struct {
		before []string
		args   string
		at     string // the step it's about
		how    string
		says   string            // of what it does about it
		tells  map[string]string // of what never answers
	}{
		{nil, "on", "run", "after", "tv-screen: couldn't start the wireless screen; putting back the monitors, the sound and your own Sunshine\n", map[string]string{
			"stop " + unit: stuck, "gone": stuck, "remove": "the monitors", "monitors": "the monitors", "start " + usersOwn: "your own Sunshine",
			"sound": "the sound",
		}},
		{[]string{"on --no-audio"}, "mirror", "run", "after", "tv-screen: couldn't start the wireless screen; putting back the screen from before and the sound\n", map[string]string{
			"stop " + unit: "the screen from before", "gone": "the screen from before", "sound": "the sound",
		}},
		{nil, "headless on", "rule", "after", "tv-screen: couldn't add the virtual screen; putting back the monitors\n", map[string]string{
			"remove": "the monitors", "monitors": "the monitors",
		}},
		{[]string{"on"}, "off", "close moonlight", "after", "tv-screen: turning the wireless screen off first; putting back the sound, the monitors and your own Sunshine\n", map[string]string{
			"stop " + unit: stuck, "gone": stuck, "default": "the sound", "sound": "the sound", "remove": "the monitors", "monitors": "the monitors",
			"start " + usersOwn: "your own Sunshine",
		}},
	} {
		for _, dead := range append([][]string{nil, all}, singly(all)...) {
			w, s, out := newWorld(t)
			for _, b := range c.before {
				again(s).Run(context.Background(), strings.Fields(b))
			}
			// The step it's about, from a run that isn't stopped
			w.step, w.steps = 0, nil
			trial, ts, _ := newWorld(t)
			for _, b := range c.before {
				again(ts).Run(context.Background(), strings.Fields(b))
			}
			trial.steps = nil
			again(ts).Run(context.Background(), strings.Fields(c.args))
			ctx, stop := context.WithCancel(context.Background())
			w.at, w.how, w.stop, w.dead = slices.Index(trial.steps, c.at)+1, c.how, stop, dead
			out.Reset()
			what := fmt.Sprintf("%s, stopped at %s, %v dead", c.args, c.at, dead)
			now := again(s)
			now.testTimeout = w.timeout
			now.Run(ctx, strings.Fields(c.args))
			stop()
			if said := out.String(); !strings.HasPrefix(said, c.says) {
				t.Errorf("%s: it said %s", what, said)
			}
			if len(dead) == 1 {
				tells := c.tells[dead[0]]
				if tells != "" && tells != stuck {
					tells = "couldn't put back " + tells + ": no answer in time" + tries
				}
				if tells != "" && !strings.Contains(out.String(), tells) {
					t.Errorf("%s: it doesn't say %q:\n%s", what, tells, out)
				}
				if tells == "" && strings.Contains(out.String(), tries) {
					t.Errorf("%s: it said %s", what, out)
				}
			}
			w.at, w.dead = 0, nil
			out.Reset()
			if code := again(s).Run(context.Background(), []string{"off"}); code != 0 || out.String() != "wireless screen off\n" {
				t.Errorf("%s, then off: exit %d, %s", what, code, out)
			}
			clean, cs, _ := newWorld(t)
			os.Remove(s.confFile())
			w.streams = clean.streams
			if got, want := look(w, s), look(clean, cs); got != want {
				t.Errorf("%s, then off:\n%s\n--- want\n%s", what, got, want)
			}
		}
	}
}

// Where the sound was stays noted when the undo can't put it back in time: Moonlight, left
// open, connected at once, and the default was Sunshine's by then.
func TestTheSoundThatWasntPutBack(t *testing.T) {
	w, s, out := newWorld(t)
	w.def = "hdmi" // not the first, which off would take without a note
	ctx, stop := context.WithCancel(context.Background())
	w.stopOn, w.how, w.dead = "run", "after", []string{"default"}
	w.stop = func() { w.connect(); stop() }
	one := again(s)
	one.testTimeout = w.timeout
	one.Run(ctx, []string{"on"})
	if !strings.Contains(out.String(), "couldn't put back the sound") || noted(s.sinkFile()) != "hdmi" {
		t.Errorf("noted %q: %s", noted(s.sinkFile()), out)
	}
	w.dead = nil
	again(s).Run(context.Background(), []string{"off"})
	if w.def != "hdmi" {
		t.Errorf("then off: the sound is on %s", w.def)
	}
}

func singly(l []string) (each [][]string) {
	for _, x := range l {
		each = append(each, []string{x})
	}
	return each
}

// Hyprland not answering once, at any look: no monitor of the user's is taken for a new one,
// and off still knows the one that's Beam's.
func TestHyprlandDoesntAnswerOnce(t *testing.T) {
	own := Monitor{Name: "HEADLESS-1", Width: 800, Height: 600, Refresh: 60, X: -800, Scale: 1} // the user's, virtual too
	for _, cmds := range [][]string{{"on"}, {"mirror"}, {"headless on"}, {"on", "on --mode 1280x720@60"}, {"on", "mirror"}, {"on", "off"}, {"on", "toggle"}} {
		for at := 1; ; at++ {
			w, s, out := newWorld(t)
			w.mons = append(w.mons, own)
			for _, b := range cmds[:len(cmds)-1] {
				again(s).Run(context.Background(), strings.Fields(b))
			}
			out.Reset()
			w.looks, w.blind = 0, at
			code := again(s).Run(context.Background(), strings.Fields(cmds[len(cmds)-1]))
			if w.looks < at {
				break
			}
			what := fmt.Sprintf("%v, look %d (exit %d, %s)", cmds, at, code, out)
			w.blind = 0
			if len(w.mons) > 3 {
				t.Errorf("%s: monitors %v", what, w.mons)
			}
			again(s).Run(context.Background(), []string{"off"})
			if fresh, _, _ := newWorld(t); w.strange != "" || !slices.Equal(w.mons, append(fresh.mons, own)) {
				t.Errorf("%s: %s, monitors %v", what, w.strange, w.mons)
			}
		}
	}
}

// A note of a monitor that Beam can't have made (an earlier one's mistake) isn't followed.
func TestOnlyItsOwnMonitor(t *testing.T) {
	w, s, _ := newWorld(t)
	for _, c := range []string{"off", "headless off", "headless on", "on", "off"} {
		note(s.outFile(), "eDP-1")
		again(s).Run(context.Background(), strings.Fields(c))
		if w.strange != "" || w.mons[0].Scale != 1.6 {
			t.Fatalf("%s: %s", c, w.strange)
		}
	}
	for _, name := range []string{"eDP-1", "DP-3", "HEADLESS-7", ""} {
		note(s.outFile(), name)
		if name == "HEADLESS-7" {
			note(s.outFile(), "HEADLESS-2") // the user's own virtual one
		}
		if _, err := s.rule(context.Background(), name, "1280x720@60", "0x0", "1"); err == nil {
			t.Errorf("%q: changed", name)
		}
	}
}

// What the undo can't do for want of an answer is told, and off does it later.
func TestHyprlandGoesQuiet(t *testing.T) {
	for _, c := range []struct{ before, args, at, says string }{
		{"", "on", "create", "tv-screen: couldn't remove the monitor TV (rimokon screen off tries again)\n"},
		{"", "on", "rule", "tv-screen: couldn't remove the monitor HEADLESS-2 (rimokon screen off tries again)\n"},
		{"headless on", "on --mode 1280x720@60", "run", "tv-screen: couldn't give the monitor HEADLESS-2 its mode from before again (3840x2160@60)\n"},
	} {
		w, s, out := newWorld(t)
		if c.before != "" {
			again(s).Run(context.Background(), strings.Fields(c.before))
		}
		ctx, stop := context.WithCancel(context.Background())
		w.steps, w.step, w.how = nil, 0, "after"
		w.stopOn, w.stop = c.at, func() { w.mute = true; stop() }
		out.Reset()
		again(s).Run(ctx, strings.Fields(c.args))
		if !strings.Contains(out.String(), c.says) {
			t.Errorf("%s, at %s: %s", c.args, c.at, out)
		}
		w.stopOn, w.mute, w.at = "", false, 0
		again(s).Run(context.Background(), []string{"off"})
		if c.at != "create" && len(w.mons) != 1 { // (one that Hyprland named itself isn't known then)
			t.Errorf("%s, at %s, then off: %v", c.args, c.at, w.mons)
		}
	}
}

// One look without an answer doesn't keep the undo from giving a monitor its mode back.
func TestOneLookThatFailsInTheUndo(t *testing.T) {
	for at := 1; at < 12; at++ {
		w, s, out := newWorld(t)
		again(s).Run(context.Background(), []string{"headless", "on"})
		was := slices.Clone(w.mons)
		w.stopOn, w.how, w.upsetBlind = "run", "fails", at
		again(s).Run(context.Background(), []string{"on", "--mode", "1280x720@60", "--scale", "1"})
		if !slices.Equal(w.mons, was) || strings.Contains(out.String(), "mode from before") {
			t.Errorf("look %d: %v, was %v\n%s", at, w.mons, was, out)
		}
	}
}

const (
	toldTV    = "tv-screen: couldn't put back what the TV showed: no answer in time (rimokon screen off tries again)\n"
	toldWont  = "tv-screen: couldn't put back what the TV showed: it won't open netflix, so it's on its Home screen\n"
	toldIsOff = "wireless screen off\n"
)

// off isn't held up by a TV that says what it shows and then never answers: the computer's part
// is done, the TV's is told, and the next off does it. One that won't open the app from before
// is on its Home screen, and that's the end of it.
func TestTheTVNeverAnswersOff(t *testing.T) {
	for _, c := range []struct {
		name, refuses, before string
		dead                  []string
		says                  string // the first off
		app                   string // after it
		then                  string // what the next says, with a TV that answers again
		last                  string
	}{
		{"the launch", "", "netflix", []string{"launch netflix"}, toldTV, "home", "", "netflix"},
		{"the close", "", "netflix", []string{"close moonlight"}, "", "netflix", "", "netflix"}, // (the app covers it)
		{"all of it", "", "netflix", []string{"close moonlight", "launch netflix", "home"}, toldTV, "moonlight", "", "netflix"},
		{"nothing to go back to", "", "moonlight", []string{"close moonlight", "home"}, toldTV, "moonlight", "", "home"},
		{"only its close", "", "moonlight", []string{"close moonlight"}, toldTV, "home", "", "home"},
		{"refused", "netflix", "netflix", nil, toldWont, "home", "", "home"},
		{"refused, then nothing", "netflix", "netflix", []string{"home"}, toldTV, "home", toldWont, "home"},
	} {
		w, s, out := newWorld(t)
		w.app = c.before
		again(s).Run(context.Background(), []string{"on"})
		w.upset, w.dead, w.refuses = true, c.dead, c.refuses
		for i, want := range [][2]string{{c.says, c.app}, {c.then, c.last}} {
			out.Reset()
			one := again(s)
			one.testTimeout = w.timeout
			if code := one.Run(context.Background(), []string{"off"}); code != 0 || out.String() != want[0]+toldIsOff || w.app != want[1] ||
				len(w.mons) != 1 || w.units[unit] {
				t.Errorf("%s, off %d: exit %d, the TV shows %s: %s", c.name, i+1, code, w.app, out)
			}
			kept := c.before == "netflix" && want[0] == toldTV
			if noted(s.appFile()) == "netflix" != kept || exists(s.closedFile()) != kept {
				t.Errorf("%s, off %d: noted %q, closed %v", c.name, i+1, noted(s.appFile()), exists(s.closedFile()))
			}
			w.upset, w.dead = false, nil
		}
	}
}

// A slow but responsive monitor is not the device that never answers.
// Model a scheduling delay longer than the formerly scaled 300 ms monitor
// deadline. This delay is fake work, not a time bound on the assertion.
func TestTheTVNeverAnswersOffSlowMonitor(t *testing.T) {
	w, s, out := newWorld(t)
	if code := again(s).Run(context.Background(), []string{"on"}); code != 0 {
		t.Fatalf("on: exit %d: %s", code, out)
	}
	w.upset, w.dead = true, []string{"launch netflix"}
	w.removing = func() { time.Sleep(400 * time.Millisecond) }
	out.Reset()
	one := again(s)
	one.testTimeout = w.timeout
	if code := one.Run(context.Background(), []string{"off"}); code != 0 || len(w.mons) != 1 || w.units[unit] ||
		out.String() != toldTV+toldIsOff {
		t.Errorf("off: exit %d, monitors %v: %s", code, w.mons, out)
	}
}

// A TV that says nothing from the start: while Moonlight is connected that's told, and the next
// off puts the app back. Once it isn't, the TV was turned off, say, and there's nothing to tell.
func TestTheTVIsSilentFromTheStart(t *testing.T) {
	for _, before := range []string{"netflix", "moonlight"} {
		for _, streaming := range []bool{true, false} {
			w, s, out := newWorld(t)
			w.app = before
			again(s).Run(context.Background(), []string{"on"})
			w.app = ""
			says, then := toldTV, map[string]string{"netflix": "netflix", "moonlight": "home"}[before]
			if !streaming {
				w.show("")
				says, then = "", "home"
			}
			out.Reset()
			code := again(s).Run(context.Background(), []string{"off"})
			kept := streaming && before == "netflix"
			if code != 0 || out.String() != says+toldIsOff || len(w.mons) != 1 || exists(s.closedFile()) != kept || exists(s.appFile()) != kept {
				t.Errorf("%s, streaming %v: exit %d, noted %q: %s", before, streaming, code, noted(s.appFile()), out)
			}
			out.Reset()
			w.app = "home" // Moonlight ended with the stream
			if again(s).Run(context.Background(), []string{"off"}); w.app != then || out.String() != toldIsOff || exists(s.closedFile()) {
				t.Errorf("%s, streaming %v, then off: the TV shows %s: %s", before, streaming, w.app, out)
			}
		}
	}
}

// After an off that the TV didn't answer, the next stream goes back to what the TV showed before
// it; to the app from before both when that was only the Home screen, or Moonlight.
func TestAnOnAfterATVThatDidntAnswer(t *testing.T) {
	for _, byHand := range []bool{false, true} {
		for shows, back := range map[string]string{"hbo": "hbo", "home": "netflix", "moonlight": "netflix", "": "netflix", "netflix": "netflix"} {
			w, s, out := newWorld(t)
			w.byHand = byHand
			again(s).Run(context.Background(), []string{"on"})
			w.upset, w.dead = true, []string{"launch netflix"}
			one := again(s)
			one.testTimeout = w.timeout
			one.Run(context.Background(), []string{"off"})
			w.upset, w.dead, w.app = false, nil, shows
			if !exists(s.closedFile()) {
				t.Fatalf("no tv-closed: %s", out)
			}
			again(s).Run(context.Background(), []string{"on"})
			if w.app != "moonlight" || noted(s.appFile()) != back || exists(s.closedFile()) {
				t.Errorf("by hand %v, %q: noted %q, closed %v, the TV shows %s", byHand, shows, noted(s.appFile()), exists(s.closedFile()), w.app)
			}
			if again(s).Run(context.Background(), []string{"off"}); w.app != back || exists(s.appFile()) {
				t.Errorf("by hand %v, %q: in the end the TV shows %s", byHand, shows, w.app)
			}
		}
	}
}

// The same when Moonlight doesn't open on it: an app the user goes to then is let be.
func TestAnOnThatDoesntOpenMoonlight(t *testing.T) {
	w, s, _ := newWorld(t)
	note(s.appFile(), "netflix")
	note(s.closedFile(), "yes")
	w.app, w.stopOn, w.how = "hbo", "open moonlight", "fails"
	again(s).Run(context.Background(), []string{"on"})
	w.app, w.stopOn = "youtube", ""
	if again(s).Run(context.Background(), []string{"off"}); w.app != "youtube" {
		t.Errorf("the TV shows %s", w.app)
	}
}

// What the TV says it did counts only if that was in time.
func TestDidInTime(t *testing.T) {
	_, s, _ := newWorld(t)
	if err := s.did(context.Background(), time.Millisecond, func(ctx context.Context) error { <-ctx.Done(); return nil }); err == nil {
		t.Error("too late, and it counts")
	}
}

// The same when it's another command that goes back: an on that an off from another terminal
// ended, a switch that lost the stream from before too, and one that a signal ended.
func TestTheTVNeverAnswersTheOthers(t *testing.T) {
	for _, refuses := range []string{"", "netflix"} {
		for _, how := range []string{"off meanwhile", "lost", "signal"} {
			w, s, out := newWorld(t)
			ctx, stop := context.WithCancel(context.Background())
			one := again(s)
			one.testTimeout = w.timeout
			freeze := func() {
				if w.refuses = refuses; refuses == "" {
					w.upset, w.dead = true, []string{"launch netflix"}
				}
			}
			switch how {
			case "off meanwhile":
				w.opening = func() {
					w.opening = nil
					for _, f := range []string{s.streamFile(), s.runningFile(), s.layoutFile()} { // as that off leaves it
						os.Remove(f)
					}
					delete(w.units, unit)
					freeze()
				}
				one.Run(ctx, []string{"on"})
			case "lost":
				again(s).Run(ctx, []string{"on"})
				w.step, w.steps, w.stopOn, w.how, w.failures = 0, nil, "run", "fails", 1
				freeze()
				one.Run(ctx, []string{"mirror"})
			case "signal":
				again(s).Run(ctx, []string{"on"})
				w.step, w.steps, w.stopOn, w.how, w.stop = 0, nil, "run", "before", stop
				freeze()
				one.Run(ctx, []string{"mirror"})
			}
			stop()
			told, not := toldTV, toldWont
			if refuses != "" {
				told, not = not, told
			}
			if strings.Count(out.String(), told) != 1 || strings.Contains(out.String(), not) || w.app != "home" {
				t.Errorf("%s, refuses %q: the TV shows %s: %s", how, refuses, w.app, out)
			}
			w.upset, w.dead, w.at, w.stopOn, w.how, w.failures = false, nil, 0, "", "", 0
			out.Reset()
			again(s).Run(context.Background(), []string{"off"})
			app := "netflix"
			if refuses != "" {
				app = "home"
			}
			if w.app != app || strings.Contains(out.String(), toldTV) || exists(s.closedFile()) || exists(s.appFile()) {
				t.Errorf("%s, refuses %q, then off: the TV shows %s, noted %q: %s", how, refuses, w.app, noted(s.appFile()), out)
			}
		}
	}
}

// The TV stops answering while Moonlight, on its way to the screen, is closed for an off from
// another terminal: what it shows isn't known, so the app from before stays noted.
func TestTheTVStopsAnsweringWhileMoonlightOpens(t *testing.T) {
	w, s, out := newWorld(t)
	w.opening = func() {
		w.app, w.opening = "netflix", nil // not there yet
		for _, f := range []string{s.streamFile(), s.runningFile(), s.layoutFile()} {
			os.Remove(f)
		}
		delete(w.units, unit)
		w.closing = func() { w.app = "" }
	}
	again(s).Run(context.Background(), []string{"on"})
	if !strings.HasSuffix(out.String(), toldTV) || noted(s.appFile()) != "netflix" || !exists(s.closedFile()) {
		t.Errorf("noted %q: %s", noted(s.appFile()), out)
	}
	w.closing, w.app = nil, "home"
	if again(s).Run(context.Background(), []string{"off"}); w.app != "netflix" {
		t.Errorf("then off: the TV shows %s", w.app)
	}
}

// With nothing to go back to, a signal as Moonlight is closed isn't a TV that doesn't answer.
func TestASignalAsMoonlightCloses(t *testing.T) {
	w, s, out := newWorld(t)
	w.app = "moonlight"
	again(s).Run(context.Background(), []string{"on"})
	ctx, stop := context.WithCancel(context.Background())
	w.step, w.steps, w.stopOn, w.how, w.stop = 0, nil, "close moonlight", "before", stop
	again(s).Run(ctx, []string{"off"})
	if w.app != "home" || strings.Contains(out.String(), "no answer") {
		t.Errorf("the TV shows %s: %s", w.app, out)
	}
}

// What becomes of the screen while Moonlight opens on the TV.
func TestWhileMoonlightOpens(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(w *world, s *Screen)
		code int
		says string
		app  string
	}{
		{"ended", func(w *world, s *Screen) { delete(w.units, unit) }, 1, "tv-screen: Sunshine stopped by itself " +
			"(see: journalctl --user -u tv-sunshine); putting back the sound, the monitors and your own Sunshine\n", "netflix"},
		{"starts again and again", func(w *world, s *Screen) { w.units[unit] = false }, 1, "tv-screen: Sunshine keeps stopping " +
			"(see: journalctl --user -u tv-sunshine); putting back the sound, the monitors and your own Sunshine\n", "netflix"},
		{"starts again and again, for a port", func(w *world, s *Screen) { w.units[unit], w.busy = false, 1 }, 1, "tv-screen: Sunshine keeps " +
			"stopping: port 47990, which Sunshine needs, is in use by a browser (see: journalctl --user -u tv-sunshine); putting back", "netflix"},
	} {
		for _, first := range []string{"", "mirror"} { // the same when switching
			w, s, out := newWorld(t)
			if c.name += " " + first; first != "" {
				again(s).Run(context.Background(), []string{first})
				out.Reset()
			}
			w.opening = func() { w.opening = nil; c.do(w, s) }
			code := again(s).Run(context.Background(), []string{"on"})
			if code != c.code || !strings.Contains(out.String(), c.says) || w.app != c.app {
				t.Errorf("%s: exit %d, the TV shows %s: %s", c.name, code, w.app, out)
			}
			clean, cs, _ := newWorld(t)
			os.Remove(s.confFile())
			w.streams = clean.streams
			if got, want := look(w, s), look(clean, cs); got != want {
				t.Errorf("%s:\n%s\n--- want\n%s", c.name, got, want)
			}
		}
	}
}

// A port that's in use stops it before Sunshine starts, which would only crash; one let go
// in time doesn't.
func TestAPortInUse(t *testing.T) {
	const why = "tv-screen: port 47990, which Sunshine needs, is in use by a browser; close it, or try again in a minute\n"
	w, s, out := newWorld(t)
	before := look(w, s)
	w.busy = 100
	code := again(s).Run(context.Background(), []string{"on"})
	if got := look(w, s); code != 1 || !strings.HasPrefix(out.String(), why) || slices.Contains(w.steps, "run") || w.app != "netflix" {
		t.Errorf("exit %d, %v: %s\n%s\n--- before\n%s", code, w.steps, out, got, before)
	} else if len(w.mons) != 1 || !w.units[usersOwn] {
		t.Errorf("not put back: %v %v", w.mons, w.units)
	}

	w.busy, w.bases = 2, nil
	os.WriteFile(s.sunDir()+"/sunshine.conf", []byte("port = 50000\n"), 0o600)
	if code := again(s).Run(context.Background(), []string{"on"}); code != 0 || w.busy != 0 || w.bases[0] != 50000 {
		t.Errorf("let go in time: exit %d, asked about %v: %s", code, w.bases, out)
	}
}

func busyOutgoingFixture(goos string) bool { return goos == "linux" }

func TestBusyOutgoingFixtureIsLinuxSpecific(t *testing.T) {
	for _, tc := range []struct {
		goos string
		want bool
	}{{"linux", true}, {"darwin", false}} {
		if got := busyOutgoingFixture(tc.goos); got != tc.want {
			t.Errorf("%s outgoing source-port fixture: %v, want %v", tc.goos, got, tc.want)
		}
	}
}

// Choose a base whose four Sunshine ports can all be had. Below the
// ephemeral range, connections out don't normally claim these ports.
func freeBusyPort(t *testing.T) int {
	t.Helper()
	port := 0
	for p := 20005; p < 32000 && port == 0; p += 30 {
		port = p
		for _, off := range []int{-5, 0, 1, 21} {
			if f, err := net.Listen("tcp4", ":"+strconv.Itoa(p+off)); err != nil {
				port = 0
			} else {
				f.Close()
			}
		}
	}
	if port == 0 {
		t.Skip("no free ports for it")
	}
	return port
}

// What ss lists counts only when the port can't be had. An occupied
// listener on the same wildcard address conflicts with the probe on both platforms.
func TestBusy(t *testing.T) {
	port := freeBusyPort(t)
	l, err := net.Listen("tcp4", ":"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, tc := range []struct {
		name, response, who string
	}{
		{"named program", `LISTEN 0 0 127.0.0.1:1 0.0.0.0:* users:(("fire fox",pid=7,fd=4),("other",pid=8,fd=4))`, "fire fox"},
		{"unknown program", `LISTEN 0 0 127.0.0.1:1 0.0.0.0:*`, "another program"},
		{"ss fails", "FAIL", "another program"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ran := says(t, "ss -tanpH="+tc.response)
			want := "port " + strconv.Itoa(port) + ", which Sunshine needs, is in use by " + tc.who
			if got := (SunshineUnit{}).Busy(context.Background(), port); got != want {
				t.Errorf("says %q, want %q", got, want)
			}
			if got := ran(); !slices.Equal(got, []string{"ss -tanpH sport = :" + strconv.Itoa(port) + " [ ]"}) {
				t.Errorf("ss ran with %v", got)
			}
		})
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	ran := says(t, "ss -tanpH=LISTEN")
	if got := (SunshineUnit{}).Busy(context.Background(), port); got != "" {
		t.Errorf("a closed listener: %q", got)
	}
	if got := ran(); !slices.Equal(got, []string{""}) {
		t.Errorf("ss ran for a free port: %v", got)
	}
}

// Linux's outgoing connection also occupies its source port for the
// bind probe. Darwin can bind a listener to that port while connected.
func TestBusyOutgoingConnection(t *testing.T) {
	if !busyOutgoingFixture(runtime.GOOS) {
		t.Skip("outgoing source-port bind conflict is Linux-specific")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	// Keep the established-connection and TIME-WAIT checks on Linux.
	port := freeBusyPort(t)
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}}
	c, err := d.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	said := func(ss string) string {
		dir := t.TempDir()
		if err := os.WriteFile(dir+"/ss", []byte("#!/bin/sh\n"+ss+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		return SunshineUnit{}.Busy(context.Background(), port)
	}
	only := `[ "$2" = "sport = :` + strconv.Itoa(port) + `" ] && echo `
	for ss, want := range map[string]string{
		only + `'ESTAB 0 0 127.0.0.1:1 127.0.0.1:2 users:(("fire fox",pid=7,fd=4),("other",pid=8,fd=4))'`: "fire fox",
		only + `'ESTAB 0 0 127.0.0.1:1 127.0.0.1:2'`:                                                      "another program", // someone else's
	} {
		if got := said(ss); got != "port "+strconv.Itoa(port)+", which Sunshine needs, is in use by "+want {
			t.Errorf("says %q, want %s", got, want)
		}
	}
	if got := said("exit 1"); !strings.HasSuffix(got, "in use by another program") {
		t.Errorf("ss says nothing: %q", got)
	}
	// The listener first: the connection it never took is reset, so this end doesn't wait in
	// FIN-WAIT-2 for an answer (a minute), when the port really is still taken
	l.Close()
	c.Close()
	// Once the closing is done, which a busy computer may take a moment for
	got := said(only + "TIME-WAIT")
	for end := time.Now().Add(2 * time.Second); got != "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		got = said(only + "TIME-WAIT")
	}
	if got != "" {
		t.Errorf("one that has ended: %q", got)
	}
}

// A signal at any moment, also while it only looks and waits: whether the screen is on then or
// all is back, the next off leaves the desktop and the TV as they were.
func TestStoppedAtAnyMoment(t *testing.T) {
	for _, cmds := range [][]string{{"on"}, {"mirror"}, {"on", "mirror"}, {"on --no-audio", "audio tv"}, {"on", "off"}} {
		for at := 1; ; at++ {
			w, s, out := newWorld(t)
			for _, b := range cmds[:len(cmds)-1] {
				again(s).Run(context.Background(), strings.Fields(b))
			}
			out.Reset()
			ctx, stop := context.WithCancel(context.Background())
			w.step, w.steps, w.asks, w.stopAt, w.stop = 0, nil, 0, at, stop
			code := again(s).Run(ctx, strings.Fields(cmds[len(cmds)-1]))
			stop()
			if w.asks < at {
				break
			}
			w.stopAt = 0
			opened := slices.Contains(w.steps, "open moonlight")
			what := fmt.Sprintf("%v, stopped at question %d (exit %d, %s)", cmds, at, code, out)
			if code == 0 {
				t.Errorf("%s: it goes on", what)
			}
			if w.app == "home" || opened && w.app != "moonlight" {
				t.Errorf("%s: the TV shows %s", what, w.app)
			}
			if len(cmds) == 1 && slices.Contains(w.steps, "launch netflix") { // (Moonlight wasn't there to close)
				t.Errorf("%s: the TV was asked for what it shows", what)
			}
			if w.app == "moonlight" && noted(s.appFile()) != "netflix" {
				t.Errorf("%s: what the TV showed is noted as %q", what, noted(s.appFile()))
			}
			again(s).Run(context.Background(), []string{"off"})
			clean, cs, _ := newWorld(t)
			os.Remove(s.confFile())
			w.streams = clean.streams
			if got, want := look(w, s), look(clean, cs); got != want {
				t.Errorf("%s, then off:\n%s\n--- want\n%s", what, got, want)
			}
			if w.app != "netflix" {
				t.Errorf("%s, then off: the TV shows %s", what, w.app)
			}
		}
	}
}

// A systemd that never answers holds up an on for as long as one stop may take, not for that
// long at each look.
func TestSystemdNeverAnswers(t *testing.T) {
	for _, dead := range []string{"gone", "stop " + unit} {
		w, s, out := newWorld(t)
		w.upset, w.dead = true, []string{dead}
		one := again(s)
		one.testTimeout = w.timeout
		if code := one.Run(context.Background(), []string{"on"}); code != 1 || !strings.HasPrefix(out.String(), "tv-screen: "+stuck) {
			t.Errorf("%s: exit %d, %s", dead, code, out)
		}
		if w.hung <= 0 || w.hung > stopLimit {
			t.Errorf("%s: unexpected deadline %v", dead, w.hung)
		}
	}
}

// A monitor that's still there after it was removed is told, and stays noted for the next off.
func TestTheMonitorStays(t *testing.T) {
	for _, late := range []int{0, 4} { // it also may be there only after some looks
		w, s, out := newWorld(t)
		ctx, stop := context.WithCancel(context.Background())
		w.stopOn, w.how, w.stop, w.stuck, w.late = "create", "after", stop, late == 0, late
		again(s).Run(ctx, []string{"on"})
		said := strings.Contains(out.String(), "couldn't remove the monitor HEADLESS-2 (rimokon screen off tries again)")
		if late > 0 {
			if said || len(w.mons) != 1 {
				t.Errorf("late: %v, %s", w.mons, out)
			}
			continue
		}
		if !said || noted(s.outFile()) != "HEADLESS-2" {
			t.Errorf("noted %q: %s", noted(s.outFile()), out)
		}
		w.stuck, w.stopOn, w.at = false, "", 0
		if again(s).Run(context.Background(), []string{"off"}); len(w.mons) != 1 {
			t.Errorf("then off: %v", w.mons)
		}
	}
}

// With no way to note the monitor, none is made.
func TestANoteThatCantBeWritten(t *testing.T) {
	w, s, out := newWorld(t)
	if err := os.MkdirAll(filepath.Join(s.outFile(), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"on", "headless on"} {
		if code := again(s).Run(context.Background(), strings.Fields(c)); code != 1 || len(w.mons) != 1 || slices.Contains(w.steps, "create") {
			t.Errorf("%s: exit %d, %v, %s", c, code, w.mons, out)
		}
	}
}

// An off that the TV doesn't answer, after a switch that closed Moonlight and was killed: it's
// said, and the next off puts the app back.
func TestTheTVDoesntAnswerOff(t *testing.T) {
	w, s, out := newWorld(t)
	again(s).Run(context.Background(), []string{"on"})
	w.app = "home"
	if err := note(s.closedFile(), "yes"); err != nil {
		t.Fatal(err)
	}
	const told = "tv-screen: couldn't put back what the TV showed: no answer in time (rimokon screen off tries again)\n"
	for _, c := range []struct{ shows, says, then string }{{"", told, ""}, {"home", "", "netflix"}} {
		out.Reset()
		w.app = c.shows
		if code := again(s).Run(context.Background(), []string{"off"}); code != 0 || out.String() != c.says+"wireless screen off\n" || w.app != c.then {
			t.Errorf("the TV says %q: exit %d, then it shows %q: %s", c.shows, code, w.app, out)
		}
		if kept := exists(s.closedFile()) && noted(s.appFile()) == "netflix"; kept != (c.says != "") || len(w.mons) != 1 {
			t.Errorf("the TV says %q: the notes are kept: %v; monitors %v", c.shows, kept, w.mons)
		}
	}
}

// After a signal a TV that never answers has a few seconds, no more.
func TestTheTVNeverAnswersASignal(t *testing.T) {
	w, s, out := newWorld(t)
	again(s).Run(context.Background(), []string{"on"})
	ctx, stop := context.WithCancel(context.Background())
	w.steps, w.stopOn, w.how, w.dead = nil, "run", "before", []string{"launch netflix"}
	w.stop = stop
	one := again(s)
	one.testTimeout = w.timeout
	one.Run(ctx, []string{"mirror"})
	if w.hung != hurriedPatience {
		t.Errorf("TV deadline %v, want %v: %s", w.hung, hurriedPatience, out)
	}
}

// With the stream from before lost too, all is off, and the TV shows what it did before it.
func TestTheStreamFromBeforeIsLostToo(t *testing.T) {
	w, s, out := newWorld(t)
	again(s).Run(context.Background(), []string{"on"})
	out.Reset()
	w.step, w.steps, w.stopOn, w.how, w.failures = 0, nil, "run", "fails", 1
	if code := again(s).Run(context.Background(), []string{"mirror"}); code != 1 || strings.Contains(out.String(), "is on again") ||
		!strings.Contains(out.String(), "it's off now") {
		t.Errorf("exit %d: %s", code, out)
	}
	if w.app != "netflix" || exists(s.appFile()) {
		t.Errorf("the TV shows %s, noted %q", w.app, noted(s.appFile()))
	}
}

// Other commands from another terminal, at every moment they can come (not in the desktop's
// part, when they wait their turn): the TV ends as the last of them has it.
func TestOthersAtAnyMoment(t *testing.T) {
	for _, first := range [][]string{{"on"}, {"on", "mirror"}, {"on --no-audio", "audio tv"}, {"on", "mirror fails"}, {"offline", "on"}} {
		for _, others := range [][]string{{"off"}, {"off", "on"}, {"mirror --scale 1"}, {"on --scale 1", "off"}, {"mirror fails"}} {
			for at := 1; ; at++ {
				w, s, out := newWorld(t)
				before := "netflix"
				// run is a command; one that fails can't start its Sunshine, but the one from before
				run := func(c string) {
					c, fails := strings.CutSuffix(c, " fails")
					if fails && w.units[unit] {
						w.step, w.steps, w.at, w.stopOn, w.how, w.failures = 0, nil, 0, "run", "fails", 0
					}
					again(s).Run(context.Background(), strings.Fields(c))
					w.stopOn, w.how, w.at = "", "", 0
				}
				for _, c := range first[:len(first)-1] {
					if c == "offline" { // Moonlight was left open, with nothing to go back to
						w.app, before = "moonlight", "home"
						continue
					}
					run(c)
				}
				came := false
				w.asks, w.stopAt, w.stop = 0, at, func() {
					dir, _ := os.Open(s.Runtime)
					free := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
					dir.Close()
					if came = free; !came {
						return
					}
					step, steps, at, on, how := w.step, w.steps, w.at, w.stopOn, w.how
					w.stopOn, w.how, w.at = "", "", 0
					for _, c := range others {
						run(c)
					}
					w.step, w.steps, w.at, w.stopOn, w.how = step, steps, at, on, how
				}
				run(first[len(first)-1])
				if w.asks < at {
					break
				}
				if !came {
					continue
				}
				what := fmt.Sprintf("%v, then %v at question %d: %s", first, others, at, out)
				if others[len(others)-1] != "off" {
					// (a failed switch doesn't open one again that was opened by hand, and says so)
					told := before == "home" && strings.Contains(out.String(), "rimokon screen on opens it")
					if w.app != "moonlight" && !told || len(w.mons)+len(w.units) < 3 {
						t.Errorf("%s: the TV shows %s", what, w.app)
					}
					run("off")
				}
				clean, cs, _ := newWorld(t)
				os.Remove(s.confFile())
				w.streams = clean.streams
				if got, want := look(w, s), look(clean, cs); got != want {
					t.Errorf("%s\n%s\n--- want\n%s", what, got, want)
				}
				if w.app != before {
					t.Errorf("%s: in the end the TV shows %s, not %s", what, w.app, before)
				}
			}
		}
	}
}

// A command waits its turn for a minute (here less), says so, and gives up.
func TestItsTurnNeverComes(t *testing.T) {
	_, s, out := newWorld(t)
	dir, err := os.Open(s.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	one := again(s)
	one.hurry = 0.01
	began := time.Now()
	code := one.Run(context.Background(), []string{"off"})
	if took := time.Since(began); code != 1 || took < 600*time.Millisecond || took > 20*time.Second ||
		out.String() != "tv-screen: waiting for another rimokon screen command to finish\n"+
			"tv-screen: another rimokon screen command is still at work; try again in a moment\n" {
		t.Errorf("exit %d after %v: %s", code, took, out)
	}
}

// lets is a command's output that runs a func once something is written.
type lets struct {
	bytes.Buffer
	then func()
}

func (l *lets) Write(b []byte) (int, error) {
	defer l.then()
	return l.Buffer.Write(b)
}

// The lock loop checks Done after finding the lock held. Use that event to
// release the second lock, since the second wait deliberately prints nothing.
type lockWaitContext struct {
	context.Context
	waiting func()
}

func (c lockWaitContext) Done() <-chan struct{} {
	c.waiting()
	return c.Context.Done()
}

// A command that waits its turn twice (for the desktop's part, then for Moonlight) says so once.
func TestItWaitsTwice(t *testing.T) {
	_, s, _ := newWorld(t)
	one := again(s)
	out := &lets{}
	one.Err = out
	for i := range 2 {
		dir, err := os.Open(s.Runtime)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		letGo := sync.OnceFunc(func() { dir.Close() })
		t.Cleanup(letGo)
		out.then = letGo
		var ctx context.Context = context.Background()
		waited := false
		if i == 1 {
			ctx = lockWaitContext{Context: ctx, waiting: func() {
				waited = true
				letGo()
			}}
		}
		did := false
		if err := one.locked(ctx, func(func()) error { did = true; return nil }); err != nil || !did {
			t.Errorf("turn %d: %v", i+1, err)
		}
		if i == 1 && !waited {
			t.Error("the second lock was never waited for")
		}
	}
	if out.String() != "tv-screen: waiting for another rimokon screen command to finish\n" {
		t.Errorf("it said %q", out.String())
	}
}

// A virtual monitor that another program makes in the same moment isn't taken for Beam's, nor
// removed. When it can't be told which is Beam's, that's said, and none is touched.
func TestAnotherProgramsMonitor(t *testing.T) {
	for _, c := range []struct {
		makes []string
		code  int
		says  string
		left  []string // after an off
	}{
		{[]string{"HEADLESS-5", "TV"}, 0, "TV is an extra screen: TV ", []string{"eDP-1", "HEADLESS-5"}},
		{[]string{"HEADLESS-2", "HEADLESS-5"}, 1, "tv-screen: the monitor HEADLESS-5 may be one that rimokon screen asked Hyprland for; " +
			"if you don't need it, remove it: hyprctl output remove HEADLESS-5\n", []string{"eDP-1", "HEADLESS-2", "HEADLESS-5"}},
	} {
		w, s, out := newWorld(t)
		w.makes = c.makes
		if code := again(s).Run(context.Background(), []string{"on"}); code != c.code || !strings.Contains(out.String(), c.says) {
			t.Errorf("%v: exit %d: %s", c.makes, code, out)
		}
		if again(s).Run(context.Background(), []string{"off"}); !slices.Equal(names(w.mons), c.left) {
			t.Errorf("%v, then off: %v", c.makes, names(w.mons))
		}
	}
	// Stopped as both appear: only TV is removed
	w, s, _ := newWorld(t)
	ctx, stop := context.WithCancel(context.Background())
	w.stopOn, w.how, w.stop = "create", "before", func() {
		w.mons = append(w.mons, Monitor{Name: "TV"}, Monitor{Name: "HEADLESS-5"})
		stop()
	}
	again(s).Run(ctx, []string{"on"})
	if !slices.Contains(names(w.mons), "HEADLESS-5") {
		t.Errorf("stopped: %v", names(w.mons))
	}
}

// Hyprland made the monitor and stopped answering before its name was known: the next command
// finds TV by itself, and of one that an older Hyprland named it says what it may be.
func TestAMonitorWhoseNameIsntKnown(t *testing.T) {
	const stray = "tv-screen: the monitor HEADLESS-2 may be one that rimokon screen asked Hyprland for; if you don't need it, " +
		"remove it: hyprctl output remove HEADLESS-2\n"
	for _, made := range []string{"TV", "HEADLESS-2"} {
		for _, next := range []string{"off", "on"} {
			w, s, out := newWorld(t)
			w.makes = []string{made}
			w.mons = append(w.mons, Monitor{Name: "HEADLESS-1", Scale: 1}) // the user's
			ctx, stop := context.WithCancel(context.Background())
			w.stopOn, w.how, w.stop = "create", "after", func() { w.mute = true; stop() }
			again(s).Run(ctx, []string{"on"})
			if !strings.Contains(out.String(), "couldn't remove the monitor TV (rimokon screen off tries again)\n") {
				t.Errorf("%s: %s", made, out)
			}
			w.mute, w.stopOn, w.at, w.makes = false, "", 0, []string{"TV"}
			out.Reset()
			again(s).Run(context.Background(), []string{next})
			if n := strings.Count(out.String(), stray); n != map[string]int{"TV": 0, "HEADLESS-2": 1}[made] || strings.Contains(out.String(), "HEADLESS-1") {
				t.Errorf("%s, then %s: %s", made, next, out)
			}
			out.Reset()
			again(s).Run(context.Background(), []string{"off"})
			want := []string{"eDP-1", "HEADLESS-1"}
			if made != "TV" {
				want = append(want, made)
			}
			if !slices.Equal(names(w.mons), want) || out.String() != toldIsOff {
				t.Errorf("%s, then %s, and off: %v: %s", made, next, names(w.mons), out)
			}
		}
	}
}

// The monitor to mirror is never Beam's own, also when a look at them gets no answer.
func TestMirrorWhenALookFails(t *testing.T) {
	for at := 1; ; at++ {
		w, s, out := newWorld(t)
		again(s).Run(context.Background(), []string{"on"})
		w.mons[0].Focused, w.mons[1].Focused = false, true
		w.looks, w.blind = 0, at
		code := again(s).Run(context.Background(), []string{"mirror"})
		if w.looks < at {
			break
		}
		if code == 0 && !strings.Contains(w.conf, "output_name = eDP-1\n") {
			t.Errorf("look %d: %s\n%s", at, out, w.conf)
		}
	}
}

// The settings are nobody else's before anything is written: a pipe holds the writer until it's read.
func TestThePrivateSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conf")
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() { done <- writePrivate(path, []byte("x")) }()
	private := false
	for end := time.Now().Add(5 * time.Second); !private && time.Now().Before(end); time.Sleep(time.Millisecond) {
		st, err := os.Stat(path)
		private = err == nil && st.Mode().Perm() == 0o600
	}
	if text, err := os.ReadFile(path); !private || string(text) != "x" || err != nil || <-done != nil {
		t.Errorf("private first: %v; %q, %v", private, text, err)
	}
}

// Where the sound was stays noted while the sound server doesn't run, and that's said.
func TestTheSoundServerIsGone(t *testing.T) {
	const told = "tv-screen: couldn't put back the sound: no answer in time (rimokon screen off tries again)\n"
	for _, how := range []string{"off", "a failed on"} {
		w, s, out := newWorld(t)
		w.def = "hdmi" // not the first, which off would take without a note
		if how == "off" {
			again(s).Run(context.Background(), []string{"on"})
			out.Reset()
			w.deaf = true
			if code := again(s).Run(context.Background(), []string{"off"}); code != 0 || out.String() != told+toldIsOff {
				t.Errorf("%s: exit %d: %s", how, code, out)
			}
		} else {
			ctx, stop := context.WithCancel(context.Background())
			w.stopOn, w.how, w.stop = "run", "after", func() { w.connect(); w.deaf = true; stop() }
			again(s).Run(ctx, []string{"on"})
			if strings.Count(out.String(), told) != 1 {
				t.Errorf("%s: %s", how, out)
			}
		}
		if noted(s.sinkFile()) != "hdmi" {
			t.Errorf("%s: noted %q", how, noted(s.sinkFile()))
		}
		w.deaf, w.stopOn, w.at, w.def = false, "", 0, "speakers"
		if again(s).Run(context.Background(), []string{"off"}); w.def != "hdmi" || exists(s.sinkFile()) {
			t.Errorf("%s, then off: the sound is on %s", how, w.def)
		}
	}
	// None was there from the start: nothing to say
	w, s, out := newWorld(t)
	w.deaf = true
	again(s).Run(context.Background(), []string{"on"})
	if again(s).Run(context.Background(), []string{"off"}); strings.Contains(out.String(), "sound") {
		t.Errorf("no sound server: %s", out)
	}
}

// Waiting for the TV ends in time also with one that stops answering meanwhile.
func TestATVThatNeverWakes(t *testing.T) {
	w, s, out := newWorld(t)
	w.asleep, w.dead = true, []string{"on"}
	one := again(s)
	one.testTimeout = w.timeout
	if code := one.Run(context.Background(), []string{"on"}); code != 0 || !strings.Contains(out.String(), "TV didn't answer yet; trying anyway\n") {
		t.Errorf("exit %d: %s", code, out)
	}
	if want := one.paced(wakePatience); w.hung != want {
		t.Errorf("wake deadline %v, want %v", w.hung, want)
	}
}

// Moonlight that may run on behind the app from before is closed before it's opened again.
func TestMoonlightBehindTheApp(t *testing.T) {
	w, s, _ := newWorld(t)
	again(s).Run(context.Background(), []string{"on"})
	w.upset, w.dead = true, []string{"close moonlight"}
	one := again(s)
	one.testTimeout = w.timeout
	if one.Run(context.Background(), []string{"off"}); w.app != "netflix" || w.units[unit] {
		t.Errorf("the TV shows %s, units %v", w.app, w.units)
	}
	w.upset, w.dead, w.steps = false, nil, nil
	again(s).Run(context.Background(), []string{"on"})
	if c, o := slices.Index(w.steps, "close moonlight"), slices.Index(w.steps, "open moonlight"); c < 0 || o < c {
		t.Errorf("the next on: %v", w.steps)
	}
}

// A scale that isn't whole (1.25, 1.5 and 1.6 are common) is the monitor's as it's given,
// with either config Hyprland runs from.
func TestAFractionalScale(t *testing.T) {
	for _, lua := range []bool{false, true} {
		w, s, out := newWorld(t)
		w.lua = lua
		if code := s.Run(context.Background(), []string{"on", "--scale", "1.5"}); code != 0 {
			t.Fatalf("lua %v: exit %d: %s", lua, code, out)
		}
		i := slices.IndexFunc(w.mons, func(m Monitor) bool { return m.Name == "HEADLESS-2" })
		if i < 0 || w.mons[i].Scale != 1.5 {
			t.Errorf("lua %v: the monitors are %+v", lua, w.mons)
		}
		if !strings.Contains(out.String(), ", scale 1.5) beside your display") {
			t.Errorf("lua %v: it said %q", lua, out)
		}
	}
}

// What the undo couldn't remove stays noted also when there was a note of one that's gone.
func TestAStaleNoteAndAMonitorThatStays(t *testing.T) {
	w, s, out := newWorld(t)
	note(s.outFile(), "HEADLESS-1")
	ctx, stop := context.WithCancel(context.Background())
	w.stopOn, w.how, w.stop, w.stuck = "create", "after", stop, true
	again(s).Run(ctx, []string{"on"})
	if noted(s.outFile()) != "HEADLESS-2" {
		t.Errorf("noted %q: %s", noted(s.outFile()), out)
	}
	w.stuck, w.stopOn, w.at = false, "", 0
	if again(s).Run(context.Background(), []string{"off"}); len(w.mons) != 1 {
		t.Errorf("then off: %v", names(w.mons))
	}
}
