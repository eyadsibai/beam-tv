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
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/screen"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// beam screen, the TV as a wireless second screen, and beam headless, its virtual monitor
// alone. internal/screen does it; here are the ways in, the settings, the signals, and an LG
// TV's end of it. Both ways in do the same:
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
	switch cfg.Kind {
	case "androidtv":
		if t := (screen.AndroidTV{}); t.Installed() {
			return t
		}
	case "lg":
		if _, err := device.Open(cfg); err != nil {
			return nil
		}
		quiet := *b // what it has to say of the TV, beam screen says its own way
		quiet.stdout, quiet.stderr = io.Discard, io.Discard
		return lgScreen{quiet, cfg}
	}
	return nil
}

// lgScreen is an LG TV, with Moonlight's webOS port. Each thing asked is a connection of its
// own: there may be a minute between two, and the TV may have been off.
type lgScreen struct {
	b   beam
	cfg device.Config
}

// asked has the TV do or say something, and stops waiting for it as ctx ends: connecting to a
// TV that doesn't answer takes 14 s whatever ctx says.
func asked[T any](ctx context.Context, t lgScreen, ask func(c *command) T) (answer T) {
	drv, err := device.Open(t.cfg)
	if err != nil {
		return answer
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

func (t lgScreen) with(ctx context.Context, do func(s device.Session) error) bool {
	return asked(ctx, t, func(c *command) bool {
		s, code := c.connect(ctx, io.Discard)
		if code != 0 {
			return false
		}
		defer s.Close()
		return ctx.Err() == nil && do(s) == nil // not once it's let be
	})
}

func (lgScreen) App() string { return "com.limelight.webos" }

func (t lgScreen) On(ctx context.Context) bool {
	return asked(ctx, t, func(c *command) bool {
		var lines strings.Builder
		c.tvStatus(ctx, &lines, io.Discard)
		return screen.SaysOn(lines.String())
	})
}

func (t lgScreen) Wake(ctx context.Context) { asked(ctx, t, func(c *command) int { return c.on(ctx) }) }

func (t lgScreen) Foreground(ctx context.Context) string {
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

func (t lgScreen) Close(ctx context.Context) {
	a := device.App{ID: t.App(), Name: "Moonlight"}
	t.with(ctx, func(s device.Session) error {
		err := s.Quit(ctx, a)
		if r, ok := s.(device.Recaller); ok {
			r.Recall(a) // what it was opened over, beam screen keeps itself
		}
		return err
	})
}

func (t lgScreen) Launch(ctx context.Context, app string) {
	t.with(ctx, func(s device.Session) error { return s.Launch(ctx, device.App{ID: app}, nil) })
}

func (lgScreen) Home(context.Context) {} // where the TV goes by itself as an app closes

func (lgScreen) OpensAfresh() bool { return false }

func (t lgScreen) Open(ctx context.Context, host string, app int) (bool, []string) {
	var params device.Params
	if host != "" {
		params = device.Params{"host_uuid": host, "host_app_id": app}
	}
	ok := t.with(ctx, func(s device.Session) error {
		return s.Launch(ctx, device.App{ID: t.App(), Name: "Moonlight"}, params)
	})
	if !ok {
		return false, []string{"Install Moonlight on the TV with 'beam devmode gui', then pair once: beam screen pair " +
			"(beam screen setup checks it all)"}
	}
	return true, nil
}
