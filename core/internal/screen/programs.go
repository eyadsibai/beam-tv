package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The programs themselves. Each run is in a process group of its own, so that a terminal's
// Ctrl-C reaches beam alone, which then ends what's running and undoes the rest; and has a
// limit on how long it may take, so that one that hangs can't keep the undo from its end.

const (
	limit     = 15 * time.Second
	unitLimit = 100 * time.Second // systemd gives a service 90 to stop
)

type result struct {
	out, err string
	failed   error
}

func (r result) ok() bool { return r.failed == nil }

func run(ctx context.Context, limit time.Duration, env []string, name string, args ...string) result {
	ctx, stop := context.WithTimeout(ctx, limit)
	defer stop()
	var out, err bytes.Buffer
	c := exec.CommandContext(ctx, name, args...)
	c.Stdout, c.Stderr = &out, &err
	if env != nil {
		c.Env = append(os.Environ(), env...)
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGTERM) }
	c.WaitDelay = time.Second
	failed := c.Run()
	return result{strings.TrimRight(out.String(), "\n"), strings.TrimSpace(err.String()), failed}
}

func installed(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// ---------- Hyprland ----------

// Hyprctl is Hyprland through hyprctl, also from outside its session (over SSH).
type Hyprctl struct {
	once sync.Once
	env  []string
}

func (*Hyprctl) Installed() bool { return installed("hyprctl") }

func (h *Hyprctl) run(ctx context.Context, args ...string) result {
	// Found once, so a signal just then mustn't settle it: each look has a limit of its own
	h.once.Do(func() { h.env = sessionEnv(context.WithoutCancel(ctx)) })
	return run(ctx, limit, h.env, "hyprctl", args...)
}

func (h *Hyprctl) Answers(ctx context.Context) bool { return h.run(ctx, "monitors").ok() }

func (h *Hyprctl) Monitors(ctx context.Context, all bool) []Monitor {
	args := []string{"-j", "monitors"}
	if all {
		args = append(args, "all")
	}
	var mons []Monitor
	if r := h.run(ctx, args...); !r.ok() || json.Unmarshal([]byte(r.out), &mons) != nil {
		return nil
	}
	return mons // ([] is an empty list, not nil)
}

func (h *Hyprctl) Create(ctx context.Context, name string) {
	h.run(ctx, "output", "create", "headless", name)
}

func (h *Hyprctl) Remove(ctx context.Context, name string) { h.run(ctx, "output", "remove", name) }

func (h *Hyprctl) Rule(ctx context.Context, name, mode, pos, scale string) string {
	r := h.run(ctx, "keyword", "monitor", name+","+mode+","+pos+","+scale)
	return r.out + r.err
}

func (h *Hyprctl) RuleLua(ctx context.Context, name, mode, pos, scale string) string {
	r := h.run(ctx, "eval", `hl.monitor({ output = "`+name+`", mode = "`+mode+`", position = "`+pos+`", scale = `+scale+" })")
	return r.out + r.err
}

// sessionEnv is what leads to the desktop's session, for beam run from outside it (over
// SSH): the newest Hyprland that answers (one that crashed leaves its folder and socket
// behind), or the newest with a socket, and its Wayland display.
func sessionEnv(ctx context.Context) []string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return nil
	}
	var env []string
	if os.Getenv("HYPRLAND_INSTANCE_SIGNATURE") == "" {
		best := ""
		for _, sig := range instances(filepath.Join(dir, "hypr")) {
			set := "HYPRLAND_INSTANCE_SIGNATURE=" + sig
			if best == "" {
				best = set
			}
			if run(ctx, 2*time.Second, []string{set}, "hyprctl", "version").ok() {
				best = set
				break
			}
		}
		if best != "" {
			env = append(env, best)
		}
	}
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		entries, _ := os.ReadDir(dir) // in order of their names
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "wayland-") && isSocket(filepath.Join(dir, e.Name())) {
				env = append(env, "WAYLAND_DISPLAY="+e.Name())
				break
			}
		}
	}
	return env
}

func isSocket(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode()&os.ModeSocket != 0
}

// instances are Hyprland's with a socket, the newest first.
func instances(dir string) []string {
	type instance struct {
		sig string
		at  time.Time
	}
	var all []instance
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if st, err := e.Info(); err == nil && e.IsDir() && isSocket(filepath.Join(dir, e.Name(), ".socket.sock")) {
			all = append(all, instance{e.Name(), st.ModTime()})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	var sigs []string
	for _, i := range all {
		sigs = append(sigs, i.sig)
	}
	return sigs
}

// OpenPage opens Sunshine's own page in the browser, and doesn't wait for it.
func OpenPage() {
	c := exec.Command("xdg-open", "https://localhost:47990")
	c.Env = append(os.Environ(), sessionEnv(context.Background())...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if c.Start() == nil {
		c.Process.Release()
	}
}

// ---------- systemd and Sunshine ----------

// Systemd is the user session, through systemctl.
type Systemd struct{}

func (Systemd) run(ctx context.Context, limit time.Duration, args ...string) result {
	return run(ctx, limit, nil, "systemctl", append([]string{"--user"}, args...)...)
}

func (s Systemd) Active(ctx context.Context, unit string) bool {
	return s.run(ctx, limit, "is-active", "-q", unit).ok()
}

func (s Systemd) Gone(ctx context.Context, unit string) (gone, ok bool) {
	r := s.run(ctx, limit, "show", unit, "-p", "LoadState", "--value")
	return r.out == "not-found", r.ok()
}

func (s Systemd) Stop(ctx context.Context, unit string) { s.run(ctx, unitLimit, "stop", unit) }

func (s Systemd) ResetFailed(ctx context.Context, unit string) {
	s.run(ctx, limit, "reset-failed", unit)
}

func (s Systemd) Start(ctx context.Context, unit string) error {
	return s.run(ctx, unitLimit, "start", unit).failed
}

// SunshineUnit is Sunshine, run by systemd-run.
type SunshineUnit struct{}

func (SunshineUnit) Installed() bool { return installed("sunshine") }

func (SunshineUnit) Run(ctx context.Context, unit, conf string) error {
	r := run(ctx, limit, nil, "systemd-run", "--user", "--unit="+strings.TrimSuffix(unit, ".service"), "--collect",
		"--property=Restart=on-failure", "--property=RestartSec=2", "sunshine", conf)
	if r.ok() || r.err == "" {
		return r.failed
	}
	lines := strings.Split(r.err, "\n")
	return errors.New(lines[len(lines)-1])
}

func (SunshineUnit) Listening(ctx context.Context) bool {
	return run(ctx, limit, nil, "ss", "-ltnH", "sport = :47989").out != ""
}

// ---------- PipeWire ----------

// Pactl is the sound server, through pactl.
type Pactl struct{}

func (Pactl) run(ctx context.Context, args ...string) result {
	return run(ctx, limit, nil, "pactl", args...)
}

// rows are the lines of pactl list short <what>, each with at least min fields.
func (p Pactl) rows(ctx context.Context, what string, min int) [][]string {
	var rows [][]string
	for _, l := range strings.Split(p.run(ctx, "list", "short", what).out, "\n") {
		if f := strings.Fields(l); len(f) >= min {
			rows = append(rows, f)
		}
	}
	return rows
}

func (p Pactl) Up(ctx context.Context) bool { return p.run(ctx, "info").ok() }

func (p Pactl) DefaultSink(ctx context.Context) string { return p.run(ctx, "get-default-sink").out }

func (p Pactl) Sinks(ctx context.Context) (sinks []Sink) {
	for _, f := range p.rows(ctx, "sinks", 2) {
		sinks = append(sinks, Sink{f[0], f[1]})
	}
	return sinks
}

func (p Pactl) Streams(ctx context.Context) (streams []Stream) {
	for _, f := range p.rows(ctx, "sink-inputs", 2) {
		streams = append(streams, Stream{f[0], f[1]})
	}
	return streams
}

var sinkName = regexp.MustCompile(`\bsink_name="?([^\s"]+)`)

func (p Pactl) NullSinks(ctx context.Context) (mods []Module) {
	for _, f := range p.rows(ctx, "modules", 3) {
		if m := sinkName.FindStringSubmatch(strings.Join(f[2:], " ")); f[1] == "module-null-sink" && m != nil {
			mods = append(mods, Module{f[0], m[1]})
		}
	}
	return mods
}

func (p Pactl) SetDefault(ctx context.Context, sink string) { p.run(ctx, "set-default-sink", sink) }
func (p Pactl) Move(ctx context.Context, stream, sink string) {
	p.run(ctx, "move-sink-input", stream, sink)
}
func (p Pactl) Unload(ctx context.Context, module string) { p.run(ctx, "unload-module", module) }

// ---------- an Android TV ----------

// AndroidTV is the TV through the Python androidtv (its driver hasn't what needs network
// debugging yet, #100's part 5), for the TV named by BEAM_TV.
type AndroidTV struct{}

// Installed says whether there's an androidtv to run.
func (AndroidTV) Installed() bool { return installed("androidtv") }

func (AndroidTV) run(ctx context.Context, args ...string) result {
	return run(ctx, onPatience, nil, "androidtv", args...)
}

func (AndroidTV) App() string { return "com.limelight" }

func (t AndroidTV) On(ctx context.Context) bool { return SaysOn(t.run(ctx, "status").out) }

func (t AndroidTV) Wake(ctx context.Context) { t.run(ctx, "on") }

func (t AndroidTV) Foreground(ctx context.Context) string { return t.run(ctx, "foreground").out }

func (t AndroidTV) Close(ctx context.Context) { t.run(ctx, "close", t.App()) }

func (t AndroidTV) Launch(ctx context.Context, app string) { t.run(ctx, "app", app) }

func (t AndroidTV) Home(ctx context.Context) { t.run(ctx, "key", "HOME") }

func (AndroidTV) OpensAfresh() bool { return true }

// Open goes straight into the stream with network debugging; without, Moonlight opens and
// the user picks the computer.
func (t AndroidTV) Open(ctx context.Context, host string, app int) (bool, []string) {
	args := []string{"moonlight"}
	if host != "" {
		args = append(args, host, strconv.Itoa(app))
	}
	r := t.run(ctx, args...)
	if !r.ok() {
		said := r.err
		if said == "" {
			said = r.out
		}
		return false, []string{said[strings.LastIndexByte(said, '\n')+1:],
			"Install Moonlight on the TV from Google Play (Moonlight Game Streaming), then pair once: beam screen pair"}
	}
	if strings.Contains(r.out+r.err, "into the stream") {
		return true, nil
	}
	return false, []string{"Moonlight opened on the TV: pick this computer, then Desktop (the first time: beam screen pair).",
		"With network debugging (beam tv adb setup) it goes straight into the stream."}
}
