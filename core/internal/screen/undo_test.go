package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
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
}

// act does one step, unless it's the one that fails.
func (w *world) act(ctx context.Context, what string, do func()) bool {
	if ctx.Err() != nil { // a program isn't started after the signal
		return false
	}
	w.step++
	w.steps = append(w.steps, what)
	if w.step != w.at {
		if w.how == "fails" && w.failures > 0 && w.at != 0 && w.step > w.at && what == w.steps[w.at-1] {
			w.failures--
			return false
		}
		do()
		return true
	}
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
	if ctx.Err() != nil {
		return nil
	}
	return slices.Clone(w.mons)
}
func (w *world) Create(ctx context.Context, name string) {
	w.act(ctx, "create", func() {
		w.mons = append(w.mons, Monitor{Name: "HEADLESS-2", Width: 1920, Height: 1080, Refresh: 60, X: 2560, Scale: 1})
	})
}
func (w *world) Remove(ctx context.Context, name string) {
	w.act(ctx, "remove", func() {
		w.mons = slices.DeleteFunc(w.mons, func(m Monitor) bool { return m.Name == name })
	})
}
func (w *world) Rule(ctx context.Context, name, mode, pos, scale string) (said string) {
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
func (w *world) RuleLua(context.Context, string, string, string, string) string { return "" }

type services struct{ *world }

func (w services) Active(ctx context.Context, unit string) bool {
	return ctx.Err() == nil && w.units[unit]
}
func (w services) Gone(ctx context.Context, unit string) bool {
	_, there := w.units[unit]
	return ctx.Err() == nil && !there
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
func (sunshine) Listening(context.Context) bool { return true }

type sound struct{ *world }

func (sound) Up(ctx context.Context) bool          { return ctx.Err() == nil }
func (w sound) DefaultSink(context.Context) string { return w.def }
func (w sound) Sinks(context.Context) (l []Sink) {
	for i, s := range w.sinks {
		l = append(l, Sink{strconv.Itoa(50 + i), s})
	}
	return l
}
func (w sound) Streams(context.Context) (l []Stream) {
	for _, id := range slices.Sorted(maps.Keys(w.streams)) {
		l = append(l, Stream{id, w.streams[id]})
	}
	return l
}
func (w sound) NullSinks(context.Context) (l []Module) {
	for id, s := range w.mods {
		l = append(l, Module{id, s})
	}
	return l
}
func (w sound) SetDefault(ctx context.Context, sink string) {
	w.act(ctx, "default", func() { w.def = sink })
}
func (w sound) Move(ctx context.Context, stream, sink string) {
	w.act(ctx, "move", func() { w.streams[stream] = sink })
}
func (w sound) Unload(ctx context.Context, module string) {
	w.act(ctx, "unload", func() {
		w.sinks = slices.DeleteFunc(w.sinks, func(s string) bool { return s == w.mods[module] })
		delete(w.mods, module)
	})
}

type pretendTV struct{ *world }

func (pretendTV) App() string                         { return "moonlight" }
func (pretendTV) On(context.Context) bool             { return true }
func (pretendTV) Wake(context.Context)                {}
func (w pretendTV) Foreground(context.Context) string { return w.app }
func (pretendTV) Home(context.Context)                {}
func (pretendTV) OpensAfresh() bool                   { return false }
func (w pretendTV) Close(ctx context.Context) {
	w.act(ctx, "close moonlight", func() {
		if w.app == "moonlight" {
			w.app = "home"
		}
	})
}
func (w pretendTV) Launch(ctx context.Context, app string) {
	w.act(ctx, "launch "+app, func() { w.app = app })
}
func (w pretendTV) Open(ctx context.Context, host string, app int) (bool, []string) {
	if !w.act(ctx, "open moonlight", func() { w.app = "moonlight" }) {
		return false, []string{"install it"}
	}
	w.connect()
	return true, nil
}

func (w *world) connect() {
	if !w.units[unit] {
		return
	}
	f, _ := os.OpenFile(w.log, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("CLIENT CONNECTED\n")
	f.Close()
	if strings.Contains(w.conf, "stream_audio = enabled") && !slices.Contains(w.sinks, "sink-sunshine-stereo") {
		w.sinks, w.def = append(w.sinks, "sink-sunshine-stereo"), "sink-sunshine-stereo"
		w.mods["9"] = "sink-sunshine-stereo"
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
				said, was := out.String(), was
				if strings.Contains(said, "Moonlight was closed on the TV") { // so the sound is this computer's again
					was = strings.ReplaceAll(was, "default sink-sunshine-stereo", "default speakers")
					was = strings.ReplaceAll(was, "42:hdmi", "42:speakers")
				}
				running := w.units[unit]
				done := c.done != "" && strings.Contains(said, c.done) || c.done == "" && slices.Contains(w.steps[:at], "run") &&
					!(w.steps[at-1] == "run")
				switch {
				case done && (c.args[0] == "headless" || running):
				case code == 0 && how == "fails": // a step whose failure doesn't matter
				case look(w, s) != was:
					t.Errorf("%s: exit %d\n%s\n--- was\n%s\n--- is\n%s", what, code, said, was, look(w, s))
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
				w.streams = clean.streams // (off moves all that plays to the default sink)
				if got, want := look(w, s), look(clean, cs); got != want {
					t.Errorf("%s, then off:\n%s\n--- want\n%s", what, got, want)
				}
			}
		}
	}
}
