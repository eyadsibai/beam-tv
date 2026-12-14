package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/screen"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// beam screen, the TV as a wireless second screen, and beam headless, its virtual monitor
// alone. internal/screen does it; here are the ways in, the settings, the signals, and an LG
// or Android TV's end of it. Both ways in do the same:
//
//	beam screen ...   through Main, as any command of the Go beam's
//	tv-screen ...     its own name (the bar's, the menu's, scripts'): .local/bin/tv-screen runs
//	                  beam-core tv-screen (Screen), and so does the bash beam for a setup Go
//	                  leaves to it, or with BEAM_NO_CORE

// screenForm says whether the words are beam screen or beam headless.
func screenForm(words []string) bool {
	return len(words) > 0 && (words[0] == "screen" || words[0] == "headless")
}

// screenOn is beam screen <args>, or beam headless <args>: the settings are exported.
func (b *beam) screenOn(ctx context.Context, words []string, tv *config.Dict) int {
	args := words[1:]
	if words[0] == "headless" {
		args = append([]string{"headless"}, args...)
	}
	if screen.Elsewhere(args) && screenHere() { // setup and pair: the bash beam runs them (until #216's D3)
		return b.declined()
	}
	return b.screen(ctx, args, tv, func(name string) string { return os.Getenv(name) })
}

func screenHere() bool { return runtime.GOOS == "linux" }

// Screen is tv-screen <args>. What it says why it failed goes to the bash beam's line when
// that ran it (BEAM_ERRFILE).
func Screen(args []string) int {
	b := &beam{argv: args, env: os.Environ(), script: os.Getenv("BEAM_SCRIPT"), stdout: os.Stdout, stderr: os.Stderr,
		pythonExe: os.Getenv("BEAM_PYTHON"), start: time.Now(), half: true}
	os.Unsetenv("BEAM_SCRIPT")
	code := b.screenHalf(context.Background(), args)
	if errfile := os.Getenv("BEAM_ERRFILE"); code != 0 && errfile != "" && b.logErr != "" {
		_ = config.WritePrivate(errfile, []byte(b.logErr+"\n")) // (beam redacts it as it reads it)
	}
	if b.endBy != 0 {
		endBySignal(b.endBy)
	}
	return code
}

func (b *beam) screenHalf(ctx context.Context, args []string) int {
	underBeam := os.Getenv("BEAM_ERRFILE") != ""
	if !underBeam && (expands() || config.NeedsMigration()) {
		// Settings only bash can read: the bash beam does, and runs this again
		if st, err := os.Stat(b.script); err == nil && !st.IsDir() {
			err := handOver(b.script, append([]string{"screen"}, args...), b.env)
			fmt.Fprintf(b.stderr, "tv-screen: can't run %s: %v\n", b.script, err)
			return 127
		}
	}
	s, err := config.Settings()
	if err != nil {
		return b.screenDie(1, "tv-screen", err)
	}
	tv, err := config.ResolveTV(os.Getenv("BEAM_TV"), s)
	if err != nil {
		return b.screenDie(2, "beam", err)
	}
	name := ""
	if tv != nil {
		name = tv.Value("name")
	}
	os.Setenv("BEAM_TV", name) // for the programs it runs
	return b.screen(ctx, args, tv, func(name string) string { return or(os.Getenv(name), s.Value(name)) })
}

func (b *beam) screenDie(code int, who string, err error) int {
	b.logErr = err.Error()
	fmt.Fprintf(b.stderr, "%s: %v\n", who, err)
	return code
}

// screen runs beam screen <args> with the TV, and its settings as setting has them.
func (b *beam) screen(ctx context.Context, args []string, tv *config.Dict, setting func(string) string) int {
	if !screenHere() {
		return b.screenDie(1, "beam", errors.New("beam screen needs Linux (Hyprland, Sunshine and Moonlight)"))
	}
	dir, err := screen.RuntimeDir()
	if err != nil {
		return b.screenDie(1, "tv-screen", err)
	}
	if screen.Elsewhere(args) {
		return b.screenSetup(args[0])
	}
	s := &screen.Screen{
		Hypr: &screen.Hyprctl{}, Units: screen.Systemd{}, Sun: screen.SunshineUnit{}, Sound: screen.Pactl{},
		TV: b.screenTV(tv), Web: screen.OpenPage,
		Defaults: screen.Options{
			Mode:   or(setting("TV_SCREEN_MODE"), "3840x2160@60"),
			Pos:    or(setting("TV_SCREEN_POS"), "auto-right"),
			Scale:  or(setting("TV_SCREEN_SCALE"), "2"),
			Audio:  or(setting("TV_SCREEN_AUDIO"), "tv"),
			Layout: or(setting("TV_SCREEN_LAYOUT"), "extend"),
		},
		ConfDir: filepath.Dir(config.ConfigDir()), Runtime: dir, Out: b.stdout, Err: b.stderr,
	}
	s.Pace, _ = strconv.ParseFloat(os.Getenv("BEAM_TEST_SCREEN_PACE"), 64) // the tests' waits are shorter
	ctx, caught := untilAnySignal(ctx, s.Nudged)
	code := s.Run(ctx, args)
	if sig := caught(); sig == syscall.SIGQUIT { // (ending by it would have Go print where it was)
		b.logErr = "stopped by a signal"
		return 128 + int(sig)
	} else if sig != 0 {
		return b.stoppedBy(sig)
	}
	b.logErr = s.Reason
	return code
}

// screenSetup becomes the guided setup, or the pairing from the terminal (screensetup.py).
func (b *beam) screenSetup(what string) int {
	path, err := exec.LookPath("python3")
	if err == nil {
		script := filepath.Join((&command{beam: b}).share(), "screensetup.py")
		err = syscall.Exec(path, []string{"python3", "-B", script, what}, os.Environ())
	}
	return b.screenDie(127, "tv-screen", fmt.Errorf("can't run python3: %v", err))
}

// screenTV is the TV's end of it, nil for a TV Beam can't wake or open Moonlight on. (None
// set up is an LG TV, as it is for every command.)
func (b *beam) screenTV(tv *config.Dict) screen.TV {
	cfg := device.Config{Kind: "lg"}
	if tv != nil {
		cfg = device.Config{Name: tv.Value("name"), Kind: tv.Value("kind"), Host: tv.Value("host"), Fields: map[string]string{}}
		for _, k := range tv.Keys() {
			cfg.Fields[k] = tv.Value(k)
		}
	}
	if _, err := device.Open(cfg); err != nil {
		return nil
	}
	quiet := *b // what it has to say of the TV, beam screen says its own way
	quiet.stdout, quiet.stderr = io.Discard, io.Discard
	tvScreen := drivenTV{quiet, cfg}
	switch cfg.Kind {
	case "lg":
		return lgScreen{tvScreen}
	case "androidtv":
		return androidScreen{tvScreen, new(atomic.Bool), b.stderr}
	}
	return nil
}

// drivenTV is what beam screen asks of an LG and an Android TV alike, through its driver.
// Each thing asked is a connection of its own: there may be a minute between two, and the TV
// may have been off.
type drivenTV struct {
	b   beam
	cfg device.Config
}

// asked has the TV do or say something, and stops waiting for it as ctx ends: connecting to
// an LG TV that doesn't answer takes 14 s whatever ctx says.
func asked[T any](ctx context.Context, t drivenTV, ask func(c *command) T) (answer T) {
	drv, err := device.Open(t.cfg)
	if err != nil {
		return answer
	}
	if p, ok := drv.(device.Prompter); ok {
		p.PromptTo(io.Discard)
	}
	c := &command{beam: &t.b, drv: drv, tv: t.cfg.Name, kind: t.cfg.Kind} // (its own: one let be may still be at it)
	done := make(chan T, 1)
	go func() { done <- ask(c) }()
	select {
	case answer = <-done:
	case <-ctx.Done():
	}
	return answer
}

// done is asked for what the TV says it did: no answer too when it's let be, and when it
// can't be asked.
func (t drivenTV) done(ctx context.Context, do func(c *command) error) error {
	type said struct {
		any bool
		err error
	}
	if r := asked(ctx, t, func(c *command) said { return said{true, do(c)} }); r.any {
		return r.err
	}
	return device.ErrNoAnswer
}

func (t drivenTV) with(ctx context.Context, do func(s device.Session) error) error {
	return t.done(ctx, func(c *command) error {
		s, err := c.drv.Connect(ctx, device.PairIfNeeded)
		if err != nil { // whatever it is, it isn't about what's asked
			return fmt.Errorf("%w: %v", device.ErrNoAnswer, err)
		}
		defer s.Close()
		if ctx.Err() != nil { // not once it's let be
			return ctx.Err()
		}
		return do(s)
	})
}

func (t drivenTV) On(ctx context.Context) bool {
	return asked(ctx, t, func(c *command) bool {
		var lines strings.Builder
		c.tvStatus(ctx, &lines, io.Discard)
		return screen.SaysOn(lines.String())
	})
}

func (t drivenTV) Wake(ctx context.Context) { asked(ctx, t, func(c *command) int { return c.on(ctx) }) }

func (t drivenTV) Foreground(ctx context.Context) string {
	return asked(ctx, t, func(c *command) string {
		s, code := c.connect(ctx, io.Discard)
		if code != 0 {
			return ""
		}
		defer s.Close()
		a, _ := s.Foreground(ctx)
		return a.ID
	})
}

// lgScreen is an LG TV, with Moonlight's webOS port.
type lgScreen struct{ drivenTV }

func (lgScreen) App() string { return "com.limelight.webos" }

func (lgScreen) AtHome(app string) bool { return app == "com.webos.app.home" }

func (t lgScreen) Close(ctx context.Context) error {
	a := device.App{ID: t.App(), Name: "Moonlight"}
	return t.with(ctx, func(s device.Session) error {
		err := s.Quit(ctx, a)
		if r, ok := s.(device.Recaller); ok {
			r.Recall(a) // what it was opened over, beam screen keeps itself
		}
		return err
	})
}

func (t lgScreen) Launch(ctx context.Context, app string) error {
	return t.with(ctx, func(s device.Session) error { return s.Launch(ctx, device.App{ID: app}, nil) })
}

func (lgScreen) Home(context.Context) error { return nil } // where the TV goes by itself as an app closes

func (lgScreen) OpensAfresh() bool { return false }

func (t lgScreen) Open(ctx context.Context, host string, app int) (open, into bool, lines []string) {
	var params device.Params
	if host != "" {
		params = device.Params{"host_uuid": host, "host_app_id": app}
	}
	err := t.with(ctx, func(s device.Session) error {
		return s.Launch(ctx, device.App{ID: t.App(), Name: "Moonlight"}, params)
	})
	if err != nil {
		return false, false, []string{"Install Moonlight on the TV with 'beam devmode gui', then pair once: beam screen pair " +
			"(beam screen setup checks it all)"}
	}
	return true, true, nil
}

// androidScreen is an Android TV, with Moonlight from Google Play. With network debugging
// Beam can close Moonlight and open it straight into the stream; without, it opens, and the
// user picks the computer.
type androidScreen struct {
	drivenTV
	said *atomic.Bool // why network debugging didn't work: told once a command
	err  io.Writer
}

func (androidScreen) App() string { return "com.limelight" }

// AtHome goes by the name: each maker may have its own (com.google.android.tvlauncher,
// com.google.android.apps.tv.launcherx).
func (androidScreen) AtHome(app string) bool { return strings.Contains(app, "launcher") }

// Close needs network debugging. Without it Moonlight stays, behind the app or the Home
// screen that's opened next (Open says how to set it up); one that's set up and fails is told.
// The TV's remote is another way to it, so that one says nothing of what's asked next.
func (t androidScreen) Close(ctx context.Context) error {
	t.adbFailed(asked(ctx, t.drivenTV, func(c *command) error {
		a, adb := c.drv.(interface{ UsesADB() bool })
		if !adb || !a.UsesADB() {
			return nil
		}
		_, err := c.drv.(device.AppCloser).CloseApp(ctx, []string{t.App()})
		return err
	}))
	return nil
}

func (t androidScreen) adbFailed(err error) {
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) && !t.said.Swap(true) {
		fmt.Fprintf(t.err, "tv-screen: couldn't reach Moonlight over the TV's network debugging: %v\n", err)
	}
}

func (t androidScreen) Launch(ctx context.Context, app string) error {
	return t.done(ctx, func(c *command) error { return c.drv.(device.AppOpener).OpenApp(ctx, []string{app}) })
}

func (t androidScreen) Home(ctx context.Context) error {
	return t.with(ctx, func(s device.Session) error { return s.Key(ctx, "HOME") })
}

func (androidScreen) OpensAfresh() bool { return true }

func (t androidScreen) Open(ctx context.Context, host string, app int) (open, into bool, lines []string) {
	var at []string
	if host != "" {
		at = []string{host, strconv.Itoa(app)}
	}
	type opened struct {
		into  bool
		noAdb error
		why   string
		away  bool // it's the TV that doesn't answer, or doesn't know this computer
	}
	r := asked(ctx, t.drivenTV, func(c *command) (r opened) {
		m, ok := c.drv.(interface {
			OpenMoonlight(ctx context.Context, host ...string) (into bool, noAdb, err error)
		})
		if !ok {
			return r
		}
		var err error
		if r.into, r.noAdb, err = m.OpenMoonlight(ctx, at...); err != nil {
			var why strings.Builder
			c.report(&why, "", err, false)
			r.into, r.why = false, or(strings.TrimSpace(why.String()), err.Error())
			r.away = errors.Is(err, device.ErrUnreachable) || errors.Is(err, device.ErrNotPaired)
		}
		return r
	})
	if ctx.Err() != nil {
		r = opened{why: "the TV didn't answer in time", away: true}
	}
	t.adbFailed(r.noAdb)
	switch {
	case r.away:
		return false, false, []string{r.why[strings.LastIndexByte(r.why, '\n')+1:]}
	case r.why != "":
		return false, false, []string{r.why[strings.LastIndexByte(r.why, '\n')+1:],
			"Install Moonlight on the TV from Google Play (Moonlight Game Streaming), then pair once: beam screen pair"}
	case r.into:
		return true, true, nil
	case r.noAdb != nil:
		return true, false, []string{"Moonlight opened on the TV: pick this computer, then Desktop (the first time: beam screen pair)."}
	}
	return true, false, []string{"Moonlight opened on the TV: pick this computer, then Desktop (the first time: beam screen pair).",
		"With network debugging (beam tv adb setup) it goes straight into the stream."}
}
