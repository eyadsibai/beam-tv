package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "write testdata/scenario.txt again, from tests/stubs/desktop.py")

func TestMain(m *testing.M) {
	if name := filepath.Base(os.Args[0]); slices.Contains(Names, name) {
		os.Exit(Main(name, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// machine is a desktop folder and a PATH of its stand-ins: this binary, or desktop.py.
type machine struct {
	t        *testing.T
	dir, bin string
	home     string
	instance string
	wayland  string
}

func newMachine(t *testing.T, python string) *machine {
	t.Helper()
	root := t.TempDir()
	m := &machine{t: t, dir: filepath.Join(root, "desktop"), bin: filepath.Join(root, "bin"), home: filepath.Join(root, "home"),
		instance: "sim-1"}
	for _, d := range []string{m.dir, m.bin, m.home} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range Names {
		at := filepath.Join(m.bin, name)
		if python == "" {
			err = os.Symlink(self, at)
		} else {
			err = os.WriteFile(at, []byte(fmt.Sprintf("#!/bin/sh\nexec python3 -I -S '%s' %s \"$@\"\n", python, name)), 0o755)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := NewState().Save(m.dir); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *machine) env() []string {
	env := []string{"PATH=" + m.bin + ":/usr/bin:/bin", "SCREEN_DESKTOP=" + m.dir, "HOME=" + m.home, "LANG=C.UTF-8",
		"HYPRLAND_INSTANCE_SIGNATURE=" + m.instance, "GORACE=atexit_sleep_ms=0"}
	if m.wayland != "" {
		env = append(env, "WAYLAND_DISPLAY="+m.wayland)
	}
	return env
}

func (m *machine) run(argv ...string) (code int, out, err string) {
	m.t.Helper()
	c := exec.Command(filepath.Join(m.bin, argv[0]), argv[1:]...)
	c.Env = m.env()
	var o, e bytes.Buffer
	c.Stdout, c.Stderr = &o, &e
	if r := c.Run(); r != nil {
		var exit *exec.ExitError
		if !errors.As(r, &exit) {
			m.t.Fatal(r)
		}
	}
	return c.ProcessState.ExitCode(), o.String(), e.String()
}

// set changes the state, as a test does: these parts of it, whole.
func (m *machine) set(changes string) {
	m.t.Helper()
	var st, ch map[string]any
	b, err := os.ReadFile(filepath.Join(m.dir, "state.json"))
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	if err == nil {
		err = json.Unmarshal([]byte(changes), &ch)
	}
	if err != nil {
		m.t.Fatal(err)
	}
	for k, v := range ch {
		if _, known := st[k]; !known {
			m.t.Fatalf("not in the desktop's state: %s", k)
		}
		st[k] = v
	}
	b, _ = json.Marshal(st)
	if err := os.WriteFile(filepath.Join(m.dir, "state.json"), b, 0o600); err != nil {
		m.t.Fatal(err)
	}
}

// canonical is JSON as Go writes it, its object keys in order, or the text as it was.
func canonical(text string) string {
	var v any
	if json.Unmarshal([]byte(text), &v) != nil {
		return text
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// read is a log of the desktop's, a JSON line each, and takes it away.
func (m *machine) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(m.dir, name))
	os.Remove(filepath.Join(m.dir, name))
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		lines = append(lines, canonical(line))
	}
	return strings.Join(lines, "\n")
}

// The steps: "$ <command line>" runs it (words split on spaces, "_" a space within one),
// "= <JSON>" changes the state, "@ <instance>" and "W <display>" set the environment, and
// "> <file> <text>" writes a file in the home.
var scenario = []string{
	// Hyprland
	"$ hyprctl version",
	"$ hyprctl -j monitors",
	"$ hyprctl monitors",
	"@ 59f9f2688ac508a0584d1462151195a6c4992f99_17",
	"$ hyprctl -j monitors",
	"@ sim-1",
	"$ hyprctl output create headless TV",
	"$ hyprctl -j monitors",
	"$ hyprctl keyword monitor TV,3840x2160@60,2560x0,1",
	"$ hyprctl keyword monitor TV,1280x720,auto,auto",
	"$ hyprctl keyword monitor TV,1920x1080@59.94,-1920x-300,1.5",
	"$ hyprctl keyword monitor nope,1920x1080@60,0x0,1",
	"$ hyprctl -j monitors all",
	"$ hyprctl output remove TV",
	"$ hyprctl output remove TV",
	"$ hyprctl dispatch nothing",
	`= {"lua": true}`,
	"$ hyprctl keyword monitor eDP-1,1920x1080@60,0x0,1",
	`$ hyprctl eval hl.monitor({_output_=_"eDP-1",_mode_=_"1920x1200@120",_position_=_"0x0",_scale_=_1.25_})`,
	"$ hyprctl eval hl.monitor(oops)",
	`= {"lua": false, "create": "HEADLESS-2", "create_late": 2}`,
	"$ hyprctl output create headless TV",
	"$ hyprctl -j monitors",
	"$ hyprctl -j monitors",
	"$ hyprctl -j monitors",
	`= {"refuse_rules": true}`,
	"$ hyprctl keyword monitor HEADLESS-2,1920x1080@60,0x0,1",
	`= {"refuse_rules": false, "profile": [1, "2560x1440"]}`,
	"$ hyprctl keyword monitor HEADLESS-2,1920x1080@60,0x0,1",
	"$ hyprctl keyword monitor HEADLESS-2,1920x1080@60,0x0,1",
	`= {"monitors": [{"name": "eDP-1", "width": 2560, "height": 1600, "refreshRate": 165.0, "x": 0, "y": 0, "scale": 1.6, "focused": true, "rule": null}, {"name": "DP-3", "width": 1920, "height": 1080, "refreshRate": 60.0, "x": 0, "y": 0, "scale": 1.0, "focused": false, "rule": null, "disabled": true}]}`,
	"$ hyprctl -j monitors",
	"$ hyprctl -j monitors all",
	"$ hyprctl monitors all",
	// The user session
	"$ systemctl is-active tv-sunshine.service",
	"$ systemctl --user is-active tv-sunshine.service",
	"$ systemctl --user show -p LoadState --value tv-sunshine.service",
	"$ systemctl --user stop tv-sunshine.service",
	"$ systemctl --user start tv-sunshine.service",
	"$ systemctl --user reset-failed tv-sunshine.service",
	"$ systemctl --user frobnicate tv-sunshine.service",
	`= {"units": {"sunshine.service": true, "app.service": false}, "start_fails": ["broken.service"]}`,
	"$ systemctl --user stop sunshine.service",
	"$ systemctl --user stop sunshine.service",
	"$ systemctl --user is-active sunshine.service",
	"$ systemctl --user start sunshine.service",
	"$ systemctl --user start sunshine.service",
	"$ systemctl --user reset-failed app.service",
	`= {"units": {"broken.service": false}}`,
	"$ systemctl --user start broken.service",
	// Sunshine, run by systemd-run
	"> sunshine.conf log_path = HOME/sunshine.log\nstream_audio = enabled\n",
	"> outside.conf log_path = /nowhere/sunshine.log\n",
	"$ systemd-run --user --unit=tv-sunshine --collect sunshine HOME/outside.conf",
	"$ systemd-run --user --unit=tv-sunshine --collect --property=Restart=on-failure sunshine HOME/sunshine.conf",
	"$ systemctl --user is-active tv-sunshine.service",
	"$ ss -ltnH sport_=_:47989",
	"$ ss -tanpH sport_=_:47990",
	"$ systemd-run --user --unit=tv-sunshine --collect sunshine HOME/sunshine.conf",
	`= {"listening": false}`,
	"$ ss -ltnH sport_=_:47989",
	`= {"listening": true, "lingers": 2}`,
	"$ systemctl --user stop tv-sunshine.service",
	"$ systemctl --user show -p LoadState --value tv-sunshine.service",
	"$ systemctl --user show -p LoadState --value tv-sunshine.service",
	"$ systemctl --user show -p LoadState --value tv-sunshine.service",
	`= {"lingers": -1}`,
	"$ systemctl --user show -p LoadState --value tv-sunshine.service",
	`= {"run_fails": 2, "dies": ["gone", "restarting"]}`,
	"$ systemd-run --user --unit=tv-sunshine --collect sunshine HOME/sunshine.conf",
	"$ systemd-run --user --unit=tv-sunshine --collect sunshine HOME/sunshine.conf",
	"$ systemd-run --user --unit=tv-sunshine --collect sunshine HOME/sunshine.conf",
	"$ systemctl --user is-active tv-sunshine.service",
	"$ systemd-run --user --unit=tv-sunshine --collect sunshine HOME/sunshine.conf",
	"$ systemctl --user is-active tv-sunshine.service",
	"$ systemctl --user stop tv-sunshine.service",
	`= {"run_fails": true}`,
	"$ systemd-run --user --unit=tv-sunshine --collect sunshine HOME/sunshine.conf",
	"$ sunshine HOME/sunshine.conf",
	// PipeWire
	"$ pactl info",
	"$ pactl get-default-sink",
	"$ pactl list short sinks",
	"$ pactl list short sink-inputs",
	"$ pactl list short modules",
	`= {"sinks": ["alsa_output.speakers", "sink-sunshine-stereo"], "modules": {"536870914": "sink-sunshine-stereo"}, "streams": {"41": "alsa_output.speakers", "7": "alsa_output.speakers"}}`,
	"$ pactl list short sinks",
	"$ pactl list short modules",
	"$ pactl set-default-sink sink-sunshine-stereo",
	"$ pactl set-default-sink sink-sunshine-stereo",
	"$ pactl set-default-sink nowhere",
	"$ pactl move-sink-input 7 sink-sunshine-stereo",
	"$ pactl move-sink-input 7 sink-sunshine-stereo",
	"$ pactl move-sink-input 99 sink-sunshine-stereo",
	"$ pactl list short sink-inputs",
	"$ pactl unload-module 536870914",
	"$ pactl unload-module 536870914",
	"$ pactl list short sinks",
	`= {"pactl": false}`,
	"$ pactl info",
	// The browser
	"$ xdg-open https://localhost:47990",
	"W wayland-1",
	"$ xdg-open https://localhost:47990",
}

// transcript runs the scenario on m: each command's exit code, what it said, and the state,
// acts and runs after it.
func transcript(t *testing.T, m *machine) string {
	var b strings.Builder
	for _, step := range scenario {
		kind, rest, _ := strings.Cut(step, " ")
		switch kind {
		case "=":
			m.set(rest)
			continue
		case "@":
			m.instance = rest
			continue
		case "W":
			m.wayland = rest
			continue
		case ">":
			name, text, _ := strings.Cut(rest, " ")
			if err := os.WriteFile(filepath.Join(m.home, name), []byte(strings.ReplaceAll(text, "HOME", m.home)), 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		argv := strings.Fields(strings.ReplaceAll(rest, "HOME", m.home))
		for i, a := range argv {
			argv[i] = strings.ReplaceAll(a, "_", " ")
		}
		code, out, err := m.run(argv...)
		var lines []string
		for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			lines = append(lines, canonical(line))
		}
		state, _ := os.ReadFile(filepath.Join(m.dir, "state.json"))
		fmt.Fprintf(&b, "%s\n  exit %d\n  out %q\n  err %q\n  state %s\n  acts %q\n  runs %q\n", step, code,
			strings.Join(lines, "\n"), err, canonical(string(state)), m.read("acts"), m.read("runs"))
	}
	return strings.ReplaceAll(b.String(), m.home, "HOME")
}

// The Go stand-in does what desktop.py did, step for step (testdata/scenario.txt is
// desktop.py's: go test -args -update writes it again, while desktop.py is there).
func TestTheSameAsDesktopPy(t *testing.T) {
	want := filepath.Join("testdata", "scenario.txt")
	if *update {
		py, err := filepath.Abs("../../../../tests/stubs/desktop.py")
		if err != nil {
			t.Fatal(err)
		}
		got := transcript(t, newMachine(t, py))
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(want, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(want)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(transcript(t, newMachine(t, "")), "\n")
	for i, line := range strings.Split(string(b), "\n") {
		if i >= len(got) || got[i] != line {
			g := ""
			if i < len(got) {
				g = got[i]
			}
			t.Fatalf("line %d:\n got %s\nwant %s", i+1, g, line)
		}
	}
}

// A hang: the run that matches waits, before or after its part, once, with "hanging" there.
func TestHang(t *testing.T) {
	m := newMachine(t, "")
	m.set(`{"hang": ["hyprctl output create", "after", 0.5]}`)
	start := time.Now()
	if code, _, _ := m.run("hyprctl", "monitors"); code != 0 || time.Since(start) > 400*time.Millisecond {
		t.Fatalf("a run that doesn't match: exit %d after %s", code, time.Since(start))
	}
	if _, err := os.Stat(filepath.Join(m.dir, "hanging")); err == nil {
		t.Fatal("hanging, for a run that doesn't match")
	}
	start = time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.run("hyprctl", "output", "create", "headless", "TV")
	}()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(m.dir, "hanging")); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no hanging")
		}
	}
	if got := m.read("acts"); got != `["hyprctl","output","create","headless","TV"]` {
		t.Fatalf("waiting after: its part should be done already, got %q", got)
	}
	<-done
	if took := time.Since(start); took < 500*time.Millisecond {
		t.Fatalf("it didn't wait: %s", took)
	}
	start = time.Now()
	m.run("hyprctl", "output", "create", "headless", "TV")
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Fatalf("it waited twice: %s", took)
	}

	// The first hang's note goes: a note left from it would read as this one's, and the run would be
	// killed before it got that far
	os.Remove(filepath.Join(m.dir, "hanging"))
	m.set(`{"hang": ["systemctl --user stop", "before", 30]}`)
	c := exec.Command("sh", "-c", `"$0" "$@" & wait`, filepath.Join(m.bin, "systemctl"), "--user", "stop", "x.service")
	c.Env = m.env()
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(m.dir, "hanging")); err == nil && m.read("runs") == "" {
			break // waiting before: nothing done yet
		}
		if time.Now().After(end) {
			t.Fatal("it never hung")
		}
	}
	// What ran it is killed outright: so is the stand-in, soon
	pids := slices.DeleteFunc(inGroup(t, c.Process.Pid), func(pid int) bool { return pid == c.Process.Pid })
	if len(pids) == 0 {
		t.Fatal("no stand-in in the group of what ran it")
	}
	c.Process.Kill()
	c.Wait()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		alive := false
		for _, pid := range pids {
			if syscall.Kill(pid, 0) == nil {
				alive = true
			}
		}
		if !alive {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the stand-in went on after what ran it was killed")
		}
	}
	if got := m.read("runs"); got != "" {
		t.Fatalf("it did its part anyway: %q", got)
	}
}

// Sunshine that can't make its log didn't start: nothing is noted of it.
func TestSunshineWithoutItsLog(t *testing.T) {
	m := newMachine(t, "")
	conf := filepath.Join(m.home, "tv-screen.conf")
	if err := os.WriteFile(conf, []byte("log_path = "+filepath.Join(m.home, "missing", "sunshine.log")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := m.run("systemd-run", "--user", "--unit=tv-sunshine", "sunshine", conf); code == 0 {
		t.Error("it started")
	}
	st, err := Load(m.dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, there := st.Units[Unit]; there || st.Run != nil {
		t.Errorf("noted as started: units %v, run %+v", st.Units, st.Run)
	}
}

// What a test sets is read back whole (Ordered keeps its order; numbers as Python wrote them).
func TestStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := NewState()
	st.Streams = Ordered{{"9", "b"}, {"41", "a"}, {"10", "c"}}
	if err := st.Save(dir); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	for _, want := range []string{`"streams":{"9":"b","41":"a","10":"c"}`, `"refreshRate":165.0`, `"scale":1.6`,
		`"profile":[0,"1920x1080"]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("state.json hasn't %s: %s", want, b)
		}
	}
	back, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, st) {
		t.Fatalf("read back:\n%+v\nwant\n%+v", back, st)
	}
}

// inGroup is the processes in the process group pgid: on Linux from /proc, as the Nix build's
// sandbox has no pgrep; on macOS, which has no /proc, from pgrep. Never none without a word.
func inGroup(t *testing.T, pgid int) []int {
	t.Helper()
	if runtime.GOOS != "linux" {
		out, err := exec.Command("pgrep", "-g", strconv.Itoa(pgid)).Output()
		if err != nil {
			t.Fatalf("pgrep -g %d: %v", pgid, err)
		}
		var pids []int
		for _, field := range strings.Fields(string(out)) {
			if pid, err := strconv.Atoi(field); err == nil {
				pids = append(pids, pid)
			}
		}
		return pids
	}
	stats, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, path := range stats {
		b, err := os.ReadFile(path)
		if err != nil {
			continue // it ended
		}
		// pid (name) state ppid pgrp ...: the name may have spaces and parentheses in it
		i := strings.LastIndex(string(b), ") ")
		if i < 0 {
			continue
		}
		var state string
		var pid, ppid, group int
		fmt.Sscan(string(b), &pid)
		if n, _ := fmt.Sscan(string(b)[i+2:], &state, &ppid, &group); n == 3 && group == pgid {
			pids = append(pids, pid)
		}
	}
	return pids
}
