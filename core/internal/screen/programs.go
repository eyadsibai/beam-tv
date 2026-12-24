package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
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

	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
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
	mu    sync.Mutex
	ready bool
	env   []string
}

func (*Hyprctl) Installed() bool { return installed("hyprctl") }

func (h *Hyprctl) run(ctx context.Context, args ...string) result {
	// Cache a completed lookup, but let a cancelled search be tried again during recovery.
	// Never make a concurrent caller wait for another caller's session probes.
	h.mu.Lock()
	env, ready := h.env, h.ready
	h.mu.Unlock()
	if !ready {
		env = sessionEnv(ctx)
		if err := ctx.Err(); err != nil {
			return result{failed: err}
		}
		h.mu.Lock()
		if !h.ready {
			h.env, h.ready = env, true
		}
		env = h.env
		h.mu.Unlock()
	}
	return run(ctx, limit, env, "hyprctl", args...)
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
			if ctx.Err() != nil {
				return nil
			}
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
func OpenPage(ctx context.Context) error {
	c := exec.Command("xdg-open", "https://localhost:47990")
	c.Env = append(os.Environ(), sessionEnv(ctx)...)
	if err := ctx.Err(); err != nil {
		return err
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return failf("couldn't open Sunshine's page with xdg-open: %v", err)
	}
	return c.Process.Release()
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

var usedBy = regexp.MustCompile(`users:\(\("([^"]+)"`)

// Busy tries each port as Sunshine does (a connection that has just ended is in nobody's way),
// and asks ss for the program that has it: it names only the user's own.
func (SunshineUnit) Busy(ctx context.Context, base int) string {
	for _, off := range []int{-5, 0, 1, 21} { // HTTPS, HTTP, its own page and RTSP
		port := strconv.Itoa(base + off)
		l, err := net.Listen("tcp4", ":"+port)
		if err == nil {
			l.Close()
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			continue
		}
		who := "another program"
		if m := usedBy.FindStringSubmatch(run(ctx, limit, nil, "ss", "-tanpH", "sport = :"+port).out); m != nil {
			who = discover.Clean(m[1])
		}
		return "port " + port + ", which Sunshine needs, is in use by " + who
	}
	return ""
}

// ---------- PipeWire ----------

// Pactl is the sound server, through pactl.
type Pactl struct{}

func (Pactl) run(ctx context.Context, args ...string) result {
	return run(ctx, limit, []string{"LC_ALL=C"}, "pactl", args...)
}

// rows are the lines of a successful pactl list short <what>, each with at least min fields.
func (p Pactl) rows(ctx context.Context, what string, min int) ([][]string, error) {
	r := p.run(ctx, "list", "short", what)
	if !r.ok() {
		return nil, failf("couldn't read the sound server's %s (pactl)", what)
	}
	var rows [][]string
	for _, l := range strings.Split(r.out, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if len(f) < min {
			return nil, failf("couldn't read the sound server's %s (pactl)", what)
		}
		rows = append(rows, f)
	}
	return rows, nil
}

// Up distinguishes a missing pactl or unavailable sound server from a failed query to it.
func (p Pactl) Up(ctx context.Context) (bool, error) {
	r := p.run(ctx, "info")
	if r.ok() {
		return true, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if errors.Is(r.failed, exec.ErrNotFound) || strings.Contains(r.err, "Connection failure: Connection refused") ||
		strings.Contains(r.err, "Connection failure: No such file or directory") {
		return false, nil
	}
	return false, failure("couldn't query the sound server (pactl info)")
}

func (p Pactl) DefaultSink(ctx context.Context) (string, error) {
	r := p.run(ctx, "get-default-sink")
	if !r.ok() || len(strings.Fields(r.out)) > 1 {
		return "", failure("couldn't read the default sound sink (pactl)")
	}
	return strings.TrimSpace(r.out), nil
}

func (p Pactl) Sinks(ctx context.Context) (sinks []Sink, err error) {
	rows, err := p.rows(ctx, "sinks", 2)
	for _, f := range rows {
		sinks = append(sinks, Sink{f[0], f[1]})
	}
	return sinks, err
}

func (p Pactl) Streams(ctx context.Context) (streams []Stream, err error) {
	rows, err := p.rows(ctx, "sink-inputs", 2)
	for _, f := range rows {
		streams = append(streams, Stream{f[0], f[1]})
	}
	return streams, err
}

var sinkName = regexp.MustCompile(`\bsink_name="?([^\s"]+)`)

func (p Pactl) NullSinks(ctx context.Context) (mods []Module, err error) {
	rows, err := p.rows(ctx, "modules", 2)
	for _, f := range rows {
		if m := sinkName.FindStringSubmatch(strings.Join(f[2:], " ")); f[1] == "module-null-sink" && m != nil {
			mods = append(mods, Module{f[0], m[1]})
		}
	}
	return mods, err
}

func (p Pactl) SetDefault(ctx context.Context, sink string) error {
	return p.run(ctx, "set-default-sink", sink).failed
}
func (p Pactl) Move(ctx context.Context, stream, sink string) error {
	err := p.run(ctx, "move-sink-input", stream, sink).failed
	if err == nil || ctx.Err() != nil {
		return err
	}
	// An input may have stopped playing since Streams found it. Moving it is then
	// unnecessary, but a failed lookup cannot establish that it went away.
	streams, readErr := p.Streams(ctx)
	if readErr != nil {
		return err
	}
	for _, input := range streams {
		if input.ID == stream {
			return err
		}
	}
	return nil
}
func (p Pactl) Unload(ctx context.Context, module string) error {
	err := p.run(ctx, "unload-module", module).failed
	if err == nil || ctx.Err() != nil {
		return err
	}
	mods, readErr := p.NullSinks(ctx)
	if readErr != nil {
		return err
	}
	for _, m := range mods {
		if m.ID == module {
			return err
		}
	}
	return nil // it has gone since the inventory was read
}

// ---------- an Android TV ----------
