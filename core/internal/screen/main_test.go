package screen

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// SAFETY. The computer the tests run on may be someone's desktop, and this package adds
// monitors, moves the sound and stops services. So TestMain takes the session away before any
// test: a scratch home and runtime folder, none of the variables that lead to a session, and a
// PATH with one folder, whose hyprctl, systemctl, ... are this test binary run as standIn. Then
// sealed checks that, and no test runs unless it holds.

// session are the variables that lead to the user's session.
var session = []string{"HYPRLAND_INSTANCE_SIGNATURE", "WAYLAND_DISPLAY", "WAYLAND_SOCKET", "DISPLAY", "SWAYSOCK",
	"DBUS_SESSION_BUS_ADDRESS", "DBUS_SYSTEM_BUS_ADDRESS", "PULSE_SERVER", "PULSE_RUNTIME_PATH", "PIPEWIRE_REMOTE",
	"PIPEWIRE_RUNTIME_DIR"}

var programs = []string{"hyprctl", "systemctl", "systemd-run", "sunshine", "pactl", "ss", "xdg-open"}

// sealed is an error unless this process, and what it runs, can reach only what's in home.
func sealed(home string) error {
	inside := func(path string) bool {
		real, err := filepath.EvalSymlinks(path)
		return err == nil && strings.HasPrefix(real+"/", home+"/")
	}
	for _, v := range session {
		if x, ok := os.LookupEnv(v); ok {
			return fmt.Errorf("%s=%s leads to a session", v, x)
		}
	}
	for _, v := range []string{"HOME", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "PATH"} { // PATH: one folder
		if !inside(os.Getenv(v)) {
			return fmt.Errorf("%s is %q, outside the scratch home", v, os.Getenv(v))
		}
	}
	for _, p := range programs {
		if at, err := exec.LookPath(p); err != nil || filepath.Dir(at) != os.Getenv("PATH") {
			return fmt.Errorf("%s is %q (%v), not the stand-in", p, at, err)
		}
	}
	return nil
}

func TestMain(m *testing.M) {
	if os.Getenv("RIMOKON_SCREEN_STANDIN") == "1" {
		os.Exit(standIn(filepath.Base(os.Args[0]), os.Args[1:]))
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(sealedRun(m))
}

func sealedRun(m *testing.M) int {
	home, err := os.MkdirTemp("", "beam-screen-tests-")
	if err == nil {
		home, err = filepath.EvalSymlinks(home)
	}
	self, err2 := os.Executable()
	if err != nil || err2 != nil {
		fmt.Fprintln(os.Stderr, err, err2)
		return 1
	}
	defer os.RemoveAll(home)
	for _, v := range session {
		os.Unsetenv(v)
	}
	for k, dir := range map[string]string{"HOME": "home", "XDG_RUNTIME_DIR": "run", "XDG_CONFIG_HOME": "config", "PATH": "bin"} {
		dir = filepath.Join(home, dir)
		os.Setenv(k, dir)
		if err := os.Mkdir(dir, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	tmpDir = filepath.Join(home, "run") // without XDG_RUNTIME_DIR: not the real /tmp
	for _, p := range programs {
		if err := os.Symlink(self, filepath.Join(home, "bin", p)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	os.Setenv("RIMOKON_SCREEN_STANDIN", "1")
	if err := sealed(home); err != nil {
		fmt.Fprintf(os.Stderr, "refusing to run: %v\n", err)
		return 1
	}
	scratch = home
	return m.Run()
}

var scratch string // the scratch home

func TestSealed(t *testing.T) {
	if err := sealed(scratch); err != nil {
		t.Fatal(err)
	}
	for _, v := range session {
		t.Run(v, func(t *testing.T) {
			t.Setenv(v, filepath.Join(scratch, "x"))
			if sealed(scratch) == nil {
				t.Error("not refused")
			}
		})
	}
	for _, v := range []string{"HOME", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "PATH"} {
		for _, to := range []string{"", "/", "/usr/bin", os.Getenv("PATH") + ":/usr/bin"} {
			t.Run(v+"="+to, func(t *testing.T) {
				t.Setenv(v, to)
				if sealed(scratch) == nil {
					t.Error("not refused")
				}
			})
		}
	}
	at := filepath.Join(scratch, "bin", "pactl")
	if err := os.Rename(at, at+"-gone"); err != nil {
		t.Fatal(err)
	}
	defer os.Rename(at+"-gone", at)
	if sealed(scratch) == nil {
		t.Error("a program that isn't the stand-in isn't refused")
	}
}

// standIn is what the programs are here: they note what they were run with, and say what
// $STANDIN_SAYS has for them ("<program> <first words>=<output>", a line each).
func standIn(name string, args []string) int {
	line := strings.Join(append([]string{name}, args...), " ")
	if p := os.Getenv("STANDIN_LOG"); p != "" {
		if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(f, "%s [%s %s]\n", line, os.Getenv("HYPRLAND_INSTANCE_SIGNATURE"), os.Getenv("WAYLAND_DISPLAY"))
			f.Close()
		}
	}
	for _, s := range strings.Split(os.Getenv("STANDIN_SAYS"), "\n") {
		if start, out, ok := strings.Cut(s, "="); ok && start != "" && strings.HasPrefix(line, start) {
			switch out {
			case "HANG":
				time.Sleep(time.Minute)
			case "FAIL":
				fmt.Fprintln(os.Stderr, "Warning: something\nFailed: it can't")
				return 1
			}
			fmt.Println(strings.ReplaceAll(out, `\n`, "\n"))
			return 0
		}
	}
	return 0
}

func says(t *testing.T, lines ...string) (ran func() []string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("STANDIN_LOG", log)
	t.Setenv("STANDIN_SAYS", strings.Join(lines, "\n"))
	return func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
}

// A program that hangs is ended when the signal comes, or its time is up, and with it what
// it has started.
func TestAProgramThatHangs(t *testing.T) {
	says(t, "hyprctl=HANG")
	for _, how := range []string{"signal", "time"} {
		ctx, stop := context.WithCancel(context.Background())
		most := time.Minute
		if how == "time" {
			most = 200 * time.Millisecond
		} else {
			time.AfterFunc(200*time.Millisecond, stop)
		}
		began := time.Now()
		if r := run(ctx, most, nil, "hyprctl", "version"); r.ok() {
			t.Errorf("%s: it worked", how)
		}
		if took := time.Since(began); took > 20*time.Second {
			t.Errorf("%s: it took %v", how, took)
		}
		stop()
	}
}

func TestWhatPactlSays(t *testing.T) {
	says(t, `pactl list short sink-inputs=41 50 7 protocol-native.c`,
		`pactl list short modules=1 libpipewire-module-rt\n9 module-null-sink sink_name=mine\n10 module-null-sink media.class=Audio/Sink sink_name="sink-sunshine-stereo" rate=48000\n11 module-null-sink rate=44100`,
		"pactl get-default-sink=alsa_output.x")
	ctx, p := context.Background(), Pactl{}
	streams, streamsErr := p.Streams(ctx)
	mods, modsErr := p.NullSinks(ctx)
	def, defErr := p.DefaultSink(ctx)
	up, upErr := p.Up(ctx)
	if streamsErr != nil || modsErr != nil || defErr != nil || upErr != nil {
		t.Fatalf("inventory: %v, %v, %v, %v", streamsErr, modsErr, defErr, upErr)
	}
	if got := fmt.Sprintln(streams, mods, def, up); got !=
		"[{41 50}] [{9 mine} {10 sink-sunshine-stereo}] alsa_output.x true\n" {
		t.Error(got)
	}
}

func TestWhySunshineDidntStart(t *testing.T) {
	ran := says(t, "systemd-run=FAIL")
	err := SunshineUnit{}.Run(context.Background(), unit, "/x.conf")
	if err == nil || err.Error() != "Failed: it can't" {
		t.Errorf("%v", err)
	}
	if got := ran()[0]; got != "systemd-run --user --unit=tv-sunshine --collect --property=Restart=on-failure "+
		"--property=RestartSec=2 sunshine /x.conf [ ]" {
		t.Error(got)
	}
}

// An id that Moonlight is told: Sunshine's own, as it works it out.
func TestAppID(t *testing.T) {
	if id := appID(streamApp); id != 958645192 {
		t.Error(id)
	}
	if id := appID("Steam"); id <= 0 {
		t.Error(id)
	}
}

func TestSaysOn(t *testing.T) {
	for status, on := range map[string]bool{"": false, "power:   Active\n": true, "power:   Active Standby": false,
		"power:   Screen Off": false, "power:   Suspend": false, "tv: x\npower:   Active\ntitle:   Standby Me\nstate: off": true,
		"app: netflix": true, "app: x\nvolume: off": false, "power:  Offline": true} {
		if SaysOn(status) != on {
			t.Errorf("%q: %v", status, !on)
		}
	}
}

// Without XDG_RUNTIME_DIR the folder is under /tmp, in one of this user's own.
func TestRuntimeDirWithoutXDG(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	dir, err := RuntimeDir()
	if want := filepath.Join(scratch, "run", fmt.Sprintf("tv-screen-%d", os.Getuid()), "tv-screen"); err != nil || dir != want {
		t.Fatalf("%q, %v", dir, err)
	}
	for _, d := range []string{dir, filepath.Dir(dir)} {
		if st, _ := os.Stat(d); st.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v", d, st.Mode())
		}
	}
	t.Cleanup(func() {
		if err := os.Chmod(filepath.Dir(dir), 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(filepath.Dir(dir), 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := RuntimeDir(); err == nil || !strings.Contains(err.Error(), "other users can write to it") {
		t.Errorf("%v", err)
	}
}
