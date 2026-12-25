//go:build linux || darwin

package contract

// The harness's own promises: no run can reach you or your TVs, nothing outlives the test
// run, and a check that should fail does.

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/screen"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// stands names the program this binary is, where its own name can't say so.
const stands = "RIMOKON_CONTRACT_STANDS_FOR"

var contractTestPrograms = Programs{"killed-run": killedRun, "which-network": whichNetwork,
	"stand-in": func([]string) int { fmt.Println("the stand-in"); return 0 }, "greeter": greeter, "leaves-one": leavesOne, "stray": stray,
	"sunshine-ports": holdsTheRange, "says-why-late": saysWhyLate, "watchdog-echo": watchdogEcho}

func TestMain(m *testing.M) {
	if os.Getenv(stands) == "without-network" {
		code, _ := withoutNamespace()
		os.Exit(code)
	}
	Main(m, contractTestPrograms)
}

// leavesOne is a lab's device that starts a program in a session of its own, which keeps its
// stderr open after the device is stopped, as a daemon that forgets to let go of it would. The
// program is this one again (stray): no other is there in every build, the Nix sandbox's has
// only /bin/sh.
func leavesOne([]string) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	stray := &exec.Cmd{Path: exe, Args: []string{"stray"}, Stderr: os.Stderr, SysProcAttr: &syscall.SysProcAttr{Setsid: true}}
	if err := stray.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("ready")
	time.Sleep(time.Hour) // until it's stopped
	return 0
}

// stray is what leavesOne leaves: it outlives the lab's wait for a device's output by far.
func stray([]string) int {
	time.Sleep(20 * time.Second)
	return 0
}

// holdsTheRange is a run in a network of its own that holds open as many connections as it's
// given ports for them, and says which of an LG TV's ports are taken then, and what beam screen's
// check of Sunshine's finds.
func holdsTheRange([]string) int {
	if code, ran := runInNamespace(); ran {
		return code
	}
	l, err := net.Listen("tcp4", "127.0.0.1:21000") // not port 0: that's from the range too
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var held []net.Conn
	for range 16 { // more than the range has
		if c, err := net.Dial("tcp4", l.Addr().String()); err == nil {
			held = append(held, c)
		}
	}
	fmt.Printf("%d connections held; an LG TV's ports: %q; screen's check: %q\n", len(held),
		taken("127.0.0.1", lg.Ports), screen.SunshineUnit{}.Busy(context.Background(), 47989))
	return 0
}

// saysWhyLate is a lab's device that fails as a program can: its stdout ends first, and why it
// ended comes on stderr a moment after.
func saysWhyLate([]string) int {
	os.Stdout.Close()
	time.Sleep(200 * time.Millisecond)
	fmt.Fprintln(os.Stderr, "the reason it ended")
	return 1
}

// greeter is a lab's device: it says hello on each connection to the address it's given, once
// it has said it's ready.
func greeter(args []string) int {
	l, err := net.Listen("tcp", args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("ready on", l.Addr())
	for {
		c, err := l.Accept()
		if err != nil {
			return 1
		}
		fmt.Fprintln(c, "hello")
		c.Close()
	}
}

// whichNetwork is a test run that says which network it's in (Linux).
func whichNetwork([]string) int {
	if code, ran := runInNamespace(); ran {
		return code
	}
	network, _ := os.Readlink("/proc/self/ns/net")
	fmt.Println(network)
	return 0
}

// What a run is given is the home's, whatever the run of the tests was started with.
func TestARunGetsNothingOfYours(t *testing.T) {
	for k, v := range map[string]string{"DISPLAY": ":77", "WAYLAND_DISPLAY": "wayland-77", "LGTV_HOST": "127.0.0.77",
		"BEAM_TV": "yours", "HOME": "/home/yours", "SSH_AUTH_SOCK": "/run/yours", "BEAM_NO_DISCOVERY": "0"} {
		t.Setenv(k, v)
	}
	h := New(t)
	r := h.Script("env; command -v systemctl hyprctl adb curl cec-client pkill; exit 0").Wait()
	want := []string{"BEAM_NO_DISCOVERY=1", "BEAM_TEST_KEY_WAIT=3600", "DBUS_SESSION_BUS_ADDRESS=unix:path=" + h.Dir + "/run/bus",
		"DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + h.Dir + "/run/bus", "GORACE=atexit_sleep_ms=0", "HOME=" + h.Dir, "HTTPS_PROXY=" + deadProxy,
		"HTTP_PROXY=" + deadProxy, "LANG=C.UTF-8", "PATH=" + h.Dir + "/bin",
		"TMPDIR=" + h.Dir + "/tmp", "XDG_CACHE_HOME=" + h.Dir + "/cache", "XDG_CONFIG_HOME=" + h.Dir + "/config",
		"XDG_DATA_HOME=" + h.Dir + "/share", "XDG_RUNTIME_DIR=" + h.Dir + "/run", "XDG_STATE_HOME=" + h.Dir + "/state",
		"http_proxy=" + deadProxy, "https_proxy=" + deadProxy}
	got := slices.DeleteFunc(strings.Split(strings.TrimSpace(r.Out), "\n"), func(s string) bool { // bash's own
		return strings.HasPrefix(s, "PWD=") || strings.HasPrefix(s, "SHLVL=") || strings.HasPrefix(s, "_=") ||
			strings.HasPrefix(s, "__CF_USER_TEXT_ENCODING=")
	})
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("a run's environment is\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestInstalledBinaryAndAliases(t *testing.T) {
	t.Parallel()
	h := New(t)
	beam, err := os.Lstat(h.Path("install/bin/beam"))
	h.must(err)
	if !beam.Mode().IsRegular() || beam.Mode()&0o111 == 0 {
		t.Fatalf("the installed rimokon is not an executable file: %s", beam.Mode())
	}
	for _, dir := range []string{"bin", "install/bin"} {
		if _, err := os.Lstat(h.Path(dir, "beam-core")); !os.IsNotExist(err) {
			t.Errorf("retired alias in %s: %v", dir, err)
		}
	}
	for _, name := range []string{"beam", "rimokon", "cast", "dlna", "tv-screen"} {
		link, err := os.Stat(h.Path("bin", name))
		h.must(err)
		if !os.SameFile(beam, link) {
			t.Errorf("%s in PATH does not name the installed binary", name)
		}
	}
	help := h.Beam("--help")
	if help.Code != 0 || help.Err != "" || !strings.Contains(help.Out, "rimokon help <command>") {
		t.Fatalf("installed rimokon --help: %+v", help)
	}
	h.Run("beam", "--help").Want(help.Code, help.Out, help.Err)
	for _, name := range []string{"cast", "dlna", "tv-screen"} {
		want := h.Run("../install/bin/"+name, "--help")
		if !strings.Contains(want.Out+want.Err, strings.TrimPrefix(name, "tv-")) {
			t.Errorf("%s --help did not identify the tool: %+v", name, want)
		}
		h.Run(name, "--help").Want(want.Code, want.Out, want.Err)
	}
}

// A packaged artifact must already be runnable. Copying it must not repair its
// permissions or hang waiting for a writer on a FIFO named beam.
func TestCopyBeamRejectsInvalidPackagedFiles(t *testing.T) {
	for name, makeFile := range map[string]func(string) error{
		"nonexecutable": func(path string) error { return os.WriteFile(path, []byte("not executable"), 0o600) },
		"fifo":          func(path string) error { return syscall.Mkfifo(path, 0o755) },
		"directory":     func(path string) error { return os.Mkdir(path, 0o755) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "beam"), filepath.Join(dir, "copy")
			if err := makeFile(src); err != nil {
				t.Fatal(err)
			}
			if err := copyBeam(src, dst); err == nil || !strings.Contains(err.Error(), "regular executable file") {
				t.Fatalf("copyBeam(%s) = %v", name, err)
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Fatalf("the invalid artifact was copied: %v", err)
			}
		})
	}
}

func TestCopyBeamRejectsWrapper(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "beam"), filepath.Join(dir, "copy")
	if err := os.WriteFile(src, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := copyBeam(src, dst); err == nil || !strings.Contains(err.Error(), "actual beam executable") {
		t.Fatalf("copyBeam(wrapper) = %v", err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("the wrapper was copied: %v", err)
	}
}

// A run that could reach you isn't started, whichever way it's asked for.
func TestAnUnsealedRunIsRefused(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	for name, c := range map[string]struct {
		spoil func(h *Home) *Home
		says  string
	}{
		"HOME":        {func(h *Home) *Home { return h.With("HOME=" + outside) }, "HOME is"},
		"TMPDIR":      {func(h *Home) *Home { return h.With("TMPDIR=" + outside) }, "TMPDIR is"},
		"config":      {func(h *Home) *Home { return h.With("XDG_CONFIG_HOME=" + outside) }, "XDG_CONFIG_HOME is"},
		"runtime dir": {func(h *Home) *Home { return h.With("XDG_RUNTIME_DIR=") }, "XDG_RUNTIME_DIR is"},
		"a folder's link": {func(h *Home) *Home {
			h.must(os.RemoveAll(h.Path("state")))
			h.must(os.Symlink(outside, h.Path("state")))
			return h
		}, "XDG_STATE_HOME is"},
		"PATH":        {func(h *Home) *Home { return h.With("PATH=" + h.Path("bin") + ":/usr/bin") }, "PATH is"},
		"session bus": {func(h *Home) *Home { return h.With("DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1/bus") }, "DBUS_SESSION_BUS_ADDRESS"},
		"two buses": {func(h *Home) *Home {
			return h.With("DBUS_SESSION_BUS_ADDRESS=unix:path=" + h.Path("run/bus") + ";unix:path=/b")
		}, "DBUS_SESSION_BUS_ADDRESS"},
		"system bus": {func(h *Home) *Home { return h.With("DBUS_SYSTEM_BUS_ADDRESS=") }, "DBUS_SYSTEM_BUS_ADDRESS"},
		"desktop": {func(h *Home) *Home {
			return h.With("HYPRLAND_INSTANCE_SIGNATURE=59f9f2688ac508a0584d1462151195a6c4992f99_17")
		}, "HYPRLAND_INSTANCE_SIGNATURE is \"59f9f2688ac508a0584d1462151195a6c4992f99_17\", not a stand-in's"},
		"an empty desktop":            {func(h *Home) *Home { return h.With("HYPRLAND_INSTANCE_SIGNATURE=") }, "not a stand-in's"},
		"a pretend desktop elsewhere": {func(h *Home) *Home { return h.With("SCREEN_DESKTOP=" + outside) }, "SCREEN_DESKTOP is"},
		"a pretend desktop nowhere":   {func(h *Home) *Home { return h.With("SCREEN_DESKTOP=") }, "SCREEN_DESKTOP is"},
		"PipeWire's":                  {func(h *Home) *Home { return h.With("PIPEWIRE_RUNTIME_DIR=/run/user/1000") }, "PIPEWIRE_RUNTIME_DIR is set"},
		"PulseAudio's":                {func(h *Home) *Home { return h.With("PULSE_RUNTIME_PATH=/run/user/1000/pulse") }, "PULSE_RUNTIME_PATH is set"},
		"a sound server":              {func(h *Home) *Home { return h.With("PULSE_SERVER=unix:/run/user/1000/pulse/native") }, "PULSE_SERVER is set"},
		"PipeWire's server":           {func(h *Home) *Home { return h.With("PIPEWIRE_REMOTE=pipewire-0") }, "PIPEWIRE_REMOTE is set"},
		"Wayland's":                   {func(h *Home) *Home { return h.With("WAYLAND_DISPLAY=wayland-1") }, "WAYLAND_DISPLAY is set"},
		"X's":                         {func(h *Home) *Home { return h.With("DISPLAY=:0") }, "DISPLAY is set"},
		"a file bash runs first":      {func(h *Home) *Home { return h.With("BASH_ENV=/etc/profile") }, "BASH_ENV is set"},
		"a file sh runs first":        {func(h *Home) *Home { return h.With("ENV=/etc/profile") }, "ENV is set"},
		"discovery":                   {func(h *Home) *Home { return h.With("BEAM_NO_DISCOVERY=0") }, "would search the network"},
		"a TV's":                      {func(h *Home) *Home { return h.With("LGTV_HOST=192.0.2.7") }, "LGTV_HOST: 192.0.2.7 isn't"},
		"a web proxy":                 {func(h *Home) *Home { return h.With("https_proxy=http://192.0.2.7:8080") }, "https_proxy: 192.0.2.7 isn't"},
		"a .local name":               {func(h *Home) *Home { return h.With("LGTV_HOST=LGwebOSTV.local") }, "looked up on the local network"},
		"an IPv6 one":                 {func(h *Home) *Home { return h.With("LGTV_HOST=[fe80::1%eth0]:3000") }, "isn't a loopback address"},
		"the config": {func(h *Home) *Home {
			h.ConfigTOML("default = 'den'\n[tv.den]\nmac = '02:00:00:00:00:01'\nkind = 'lg'\nhost = '192.0.2.7'\n")
			return h
		}, "192.0.2.7 isn't a loopback address"},
		"what rimokon has learned": {func(h *Home) *Home {
			h.File("config/beam/learned", "BEAM_TV_den='lg 192.0.2.7'\n", 0o600)
			return h
		}, "192.0.2.7 isn't a loopback address"},
		"what rimokon keeps": {func(h *Home) *Home {
			h.must(os.MkdirAll(h.Path("state/beam"), 0o700))
			h.File("state/beam/learned", "BEAM_TV_den='lg tv'\n", 0o600)
			return h
		}, "state/beam/learned: tv isn't a loopback address"},
		"its cache": {func(h *Home) *Home {
			h.must(os.MkdirAll(h.Path("cache/beam"), 0o700))
			h.File("cache/beam/tv", `{"host": "192.0.2.7"}`, 0o600)
			return h
		}, "192.0.2.7 isn't a loopback address"},
		"a name in the config": {func(h *Home) *Home {
			h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = 'tv'\n")
			return h
		}, "tv isn't a loopback address"},
		"a speaker's name in the config": {func(h *Home) *Home {
			h.ConfigTOML("[speaker.den]\nkind = 'heos'\nhost = 'speaker'\n")
			return h
		}, "speaker isn't a loopback address"},
		"a Sonos's": {func(h *Home) *Home {
			h.ConfigTOML("[speaker.den]\nkind = 'sonos'\nhost = 'arc'\n")
			return h
		}, "arc isn't a loopback address"},
		"a variable in the config": {func(h *Home) *Home {
			h.ConfigTOML("[tv.den]\nkind = 'lg'\nhost = '$A'\n")
			return h
		}, "$A isn't a loopback address"},
		"a number in the config": {func(h *Home) *Home {
			h.ConfigTOML("[tv.den]\nkind = 'lg'\nhost = '3232235777'\n")
			return h
		}, "3232235777 isn't a loopback address"},
		"a scene": {func(h *Home) *Home {
			h.must(os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
			h.File("config/beam/scenes/movie", "beam -t lg:tv on\n", 0o600)
			return h
		}, "scenes/movie: tv isn't a loopback address"},
		"a config that's a link": {func(h *Home) *Home {
			h.must(os.WriteFile(filepath.Join(outside, "config"), []byte("default = 'den'\n"), 0o600))
			h.must(os.Symlink(filepath.Join(outside, "config"), h.Path("config/beam/config.toml")))
			return h
		}, "is a link that leads out"},
		"a name in the environment":   {func(h *Home) *Home { return h.With("LGTV_HOST=tv") }, "LGTV_HOST: tv isn't"},
		"a TV in the environment":     {func(h *Home) *Home { return h.With("BEAM_TV_den=lg tv") }, "BEAM_TV_den: tv isn't"},
		"a number in the environment": {func(h *Home) *Home { return h.With("CAST_HOST=10.1") }, "CAST_HOST: 10.1 isn't"},
		"stdin":                       {func(h *Home) *Home { return h.Input("setup\n192.0.2.7\n") }, "stdin: 192.0.2.7 isn't"},
		"a tool that's another": {func(h *Home) *Home {
			bash, err := exec.LookPath("bash")
			h.must(err)
			h.must(os.Remove(h.Path("bin/jq")))
			h.must(os.Symlink(bash, h.Path("bin/jq")))
			return h
		}, "neither the plain tool"},
		"a real program": {func(h *Home) *Home {
			ls, err := exec.LookPath("ls")
			h.must(err)
			h.must(os.Symlink(ls, h.Path("bin/systemctl")))
			return h
		}, "neither the plain tool"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := New(t)
			h.File("install/bin/beam", "#!/bin/sh\ntouch \"$HOME/beam-was-run\"\n", 0o755)
			bad := c.spoil(h)
			for way, start := range map[string]func(h *Home){
				"Beam":     func(h *Home) { h.Beam("status") },
				"Start":    func(h *Home) { h.Start("status") },
				"Terminal": func(h *Home) { h.Terminal("remote") },
				"Script":   func(h *Home) { h.Script("beam status") },
				"Program":  func(h *Home) { h.Program("cat") },
				"Run":      func(h *Home) { h.Run("cat") },
			} {
				if said := failures(t, bad, start); !strings.Contains(said, c.says) || !strings.Contains(said, "wasn't run") {
					t.Errorf("%s said %q, want %q", way, said, c.says)
				}
			}
			if _, err := os.Stat(h.Path("beam-was-run")); err == nil {
				t.Error("beam ran")
			}
		})
	}
	for _, arg := range []string{"lg:192.0.2.7", "lg:tv.local", "lg:fe80::1", "lg:tv", "tv.lan", "lg:3232235777", "3232235777",
		"0xc0a80101", "10.1", "sonos:10.1"} {
		t.Run("argument "+arg, func(t *testing.T) {
			h := New(t)
			for way, start := range map[string]func(h *Home){
				"Beam":     func(h *Home) { h.Beam("-t", arg, "status") },
				"Script":   func(h *Home) { h.Script("beam -t " + arg + " status") },
				"Terminal": func(h *Home) { h.Terminal("-t", arg, "remote") },
			} {
				if said := failures(t, h, start); !strings.Contains(said, "wasn't run") {
					t.Errorf("%s said %q", way, said)
				}
			}
		})
	}
	t.Run("a script that changes the PATH", func(t *testing.T) {
		for _, script := range []string{"PATH=/usr/bin beam status", "export PATH+=:/usr/bin", "env HOME=/ beam status", "BEAM_NO_DISCOVERY=0 rimokon"} {
			if said := failures(t, New(t), func(h *Home) { h.Script(script) }); !strings.Contains(said, "wasn't run") {
				t.Errorf("%s: it said %q", script, said)
			}
		}
	})
}

// The wireless screen's stand-ins are let through: a pretend Hyprland, by the name its
// instance has (sim-<n>), and the pretend desktop's folder in the home.
func TestAPretendDesktop(t *testing.T) {
	t.Parallel()
	h := New(t)
	h.must(os.Mkdir(h.Path("desktop"), 0o700))
	h.With("HYPRLAND_INSTANCE_SIGNATURE=sim-1", "SCREEN_DESKTOP="+h.Path("desktop")).
		Run("sh", "-c", `echo "$HYPRLAND_INSTANCE_SIGNATURE $SCREEN_DESKTOP"`).Want(0, "sim-1 "+h.Path("desktop")+"\n", "")
}

// A host Beam would find is refused, however the setting is written, and one that's loopback
// is let through.
func TestAHostAsBeamFindsIt(t *testing.T) {
	t.Parallel()
	config := func(text string) func(h *Home) *Home {
		return func(h *Home) *Home { h.File("config/beam/learned", text, 0o600); return h }
	}
	env := func(kv string) func(h *Home) *Home { return func(h *Home) *Home { return h.With(kv) } }
	stdin := func(text string) func(h *Home) *Home { return func(h *Home) *Home { return h.Input(text) } }
	file := func(name, text string) func(h *Home) *Home {
		return func(h *Home) *Home {
			h.must(os.MkdirAll(filepath.Dir(h.Path(name)), 0o700))
			h.File(name, text, 0o600)
			return h
		}
	}
	for name, c := range map[string]struct {
		give func(h *Home) *Home
		ok   bool
	}{
		"a speaker's bare address is a name":     {config("BEAM_SPEAKER_den=arc\n"), false},
		"discovery put back":                     {config("BEAM_NO_DISCOVERY=0\n"), false},
		"discovery no longer off":                {config("A=1; unset A BEAM_NO_DISCOVERY\n"), false},
		"discovery not exported":                 {config("export -n BEAM_NO_DISCOVERY\n"), false},
		"another PATH, learned":                  {file("state/beam/learned", "export PATH=/usr/bin\n"), false},
		"after a comment's \\":                   {config("#\\\nBEAM_SPEAKER_den=arc\n"), false},
		"auto, which isn't a host":               {config("BEAM_TV_den=\"lg auto\"\n"), false},
		"a device for an LG":                     {env("LGTV_HOST=/dev/cec0"), false},
		"a library":                              {config("BEAM_LIBRARY_home=\"jellyfin http://tv:8096/?a=b user=1\"\n"), false},
		"a library without http":                 {config("BEAM_LIBRARY_home=\"plex tv:32400\"\n"), false},
		"quotes inside an address":               {config("BEAM_SPEAKER_den=192.0.\"2.7\"\n"), false},
		"quotes inside a TV's address":           {config("BEAM_TV_den=\"samsung 192.0.\"2.7\n"), false},
		"the speaker to use":                     {config("BEAM_SPEAKER=10.1\n"), false},
		"the speaker to use, exported":           {config("export A=1 BEAM_SPEAKER=10.1\n"), false},
		"the Sonos to use":                       {config("BEAM_SONOS=10.1\n"), false},
		"no quotes":                              {config("BEAM_TV_den=samsung tv\n"), false},
		"an escaped space":                       {config("BEAM_TV_den=lg\\ tv\n"), false},
		"a variable for the kind":                {config("A=samsung\nBEAM_TV_den=\"$A tv\"\n"), false},
		"a command for both":                     {config("BEAM_TV_den=`echo lg tv`\n"), false},
		"after U+2028":                           {config("A=1\u2028BEAM_TV_den=\"lg tv\"\n"), false},
		"after a semicolon":                      {config("A=1; BEAM_SPEAKER_den=arc\n"), false},
		"over two lines":                         {config("BEAM_SPEAKER_den=ar\\\nc\n"), false},
		"over two lines, after a kind":           {config("BEAM_TV_den=\"lg\\\n tv\"\n"), false},
		"added to":                               {config("BEAM_TV_den=lg\nBEAM_TV_den+=\" tv\"\n"), false},
		"over two lines, no quotes":              {config("BEAM_TV_den=lg\\\n tv\n"), false},
		"a variable for all of it":               {config("A='lg tv'\nBEAM_TV_den=\"$A\"\n"), false},
		"fields first":                           {config("BEAM_TV_den=\"mac=02:00:00:00:00:01 lg x=y tv\"\n"), false},
		"LG's server in the config":              {config("LGTV_DEVMODE_URL=http://tv\n"), false},
		"the config from before Rimokon":         {file("config/media/config", "MEDIA_SONOS=10.1\n"), false},
		"LG's config from before Rimokon":        {file("config/lgtv/config.json", `{"host": "tv"}`), false},
		"a number in it":                         {file("config/lgtv/config.json", `{"host": "10.1"}`), false},
		"state":                                  {file("state/beam/tvs.json", `{"tvs": [{"Host": "tv"}]}`), false},
		"a number in state":                      {file("state/beam/tvs.json", `{"host": "10.1"}`), false},
		"a whole number in state":                {file("state/beam/tvs.json", `{"ip": 3232235777}`), false},
		"state, a value a line":                  {file("state/beam/seen", "{\"a\": 1}\n{\"address\": \"tv\"}\n"), false},
		"state, a value over lines":              {file("state/beam/tvs.json", "{\n \"host\":\n \"tv\"\n}\n"), false},
		"a scene's speaker":                      {file("config/beam/scenes/movie", "beam -s 10.1 vol 5\n"), false},
		"a speaker of a kind in the environment": {env("BEAM_SPEAKER=sonos:arc"), false},
		"a speaker's number in the environment":  {env("BEAM_SPEAKER=heos:10.1"), false},
		"the speaker in the environment":         {env("BEAM_SPEAKER=10.1"), false},
		"the Sonos in the environment":           {env("BEAM_SONOS=10.1"), false},
		"LG's server":                            {env("LGTV_DEVMODE_URL=http://tv"), false},
		"LG's server, a user first":              {env("LGTV_DEVMODE_URL=http://127.0.0.1@tv/x"), false},
		"a proxy":                                {env("ALL_PROXY=http://tv:80"), false},
		"a proxy without http":                   {env("https_proxy=tv:80"), false},
		"a name with a dot, typed":               {stdin("tv.example\n"), false},
		"a name with a dot among other lines":    {stdin("key up\n tv.example \r\nkey down\n"), false},
		"a number with a dot after it":           {stdin("10.1.\n"), false},
		"full-width digits":                      {stdin("\uff11\uff19\uff12.0.2.7\n"), false},
		"another script's digits, its full stop": {stdin("\u0661\u0669\u0662\u30020\u30022\u30027\n"), false},
		"a vertical tab after it":                {stdin("192.0.2.7\v\n"), false},
		"a vertical tab after a number":          {stdin("10.1\v\n"), false},
		"a character that doesn't show":          {stdin("192.0\u200b.2.7\n"), false},

		"loopback, all ways": {config("A=tv\nBEAM_TV=$A\nBEAM_TV_den=lg\\ 127.0.0.1\nBEAM_TV_bed=\"samsung 127.0.0.2\"\nBEAM_SPEAKER_den=127.0.0.3\n" +
			"BEAM_SPEAKER=den\nBEAM_SONOS_arc=127.0.0.4\nBEAM_TV_cec=\"cec auto speaker=den\"\nLGTV_DEVMODE_URL=http://127.0.0.1:99/x\n"), true},
		"a speaker's name":                 {env("BEAM_SPEAKER=den"), true},
		"a library on loopback":            {config("BEAM_LIBRARY_home=\"jellyfin http://127.0.0.1:8096 user=1\"\n"), true},
		"an adapter":                       {config("BEAM_TV_den=\"cec /dev/cec0\"\nBEAM_TV_bed=\"hdmi auto\"\n"), true},
		"a speaker on loopback":            {env("BEAM_SPEAKER=heos:127.0.0.3"), true},
		"no proxy for a name":              {env("no_proxy=tv"), true},
		"a proxy on loopback without http": {env("https_proxy=127.0.0.1:9"), true},
		"state on loopback":                {file("state/beam/tvs.json", `{"host": "127.0.0.1", "ip": null, "address": ""}`), true},
		"what is typed, harmlessly":        {stdin("key up\ntext hello\nden\n5\n127.0.0.1\nhttps://example.com/a.mp4\n"), true},
		"half of an address":               {stdin("127.0.0."), true},
	} {
		t.Run(name, func(t *testing.T) {
			h := c.give(New(t))
			if said := failures(t, h, func(h *Home) { h.Script("exit 0").Wait() }); (said == "") != c.ok {
				t.Errorf("it said %q", said)
			}
		})
	}
}

// What's written to a run as it goes is checked too, though an address comes in parts.
func TestWhatIsTypedIsChecked(t *testing.T) {
	t.Parallel()
	h := New(t)
	for how, write := range map[string]func(h *Home){
		"Write": func(h *Home) { p := h.Script("cat"); p.Write("a\n3232"); p.Write("235777\n") },
		"Type":  func(h *Home) { tm := h.Terminal("log"); tm.Type("3232"); tm.Type("235777\r") },
	} {
		if said := failures(t, h, write); !strings.Contains(said, "wasn't sent") {
			t.Errorf("%s: it said %q", how, said)
		}
	}
}

// A link from one place in the home to another is fine, and what's there is checked as well.
func TestALinkInTheHome(t *testing.T) {
	t.Parallel()
	h := New(t)
	h.File("kept", "log.debug = true\n", 0o600)
	h.must(os.Symlink(h.Path("kept"), h.Path("config/beam/config.toml")))
	h.Script("exit 0").Wait().Want(0, "", "")
	h.File("kept", "[tv.den]\nkind = 'lg'\nhost = 'tv'\n", 0o600)
	if said := failures(t, h, func(h *Home) { h.Script("exit 0") }); !strings.Contains(said, "tv isn't a loopback") {
		t.Errorf("it said %q", said)
	}
}

// TestInetAton holds the seal's reading of a host written as numbers to the C library's
// (inet_aton, which getaddrinfo tries first): what it can't read goes to the resolver as a
// name, so a careless reading could call loopback what is looked up on the network.
func TestInetAton(t *testing.T) {
	for host, want := range map[string]string{
		"127.0.0.1": "127.0.0.1", "127.1": "127.0.0.1", "0177.0.0.1": "127.0.0.1", "0x7f.1": "127.0.0.1",
		"0X7F.0.0.1": "127.0.0.1", "017700000001": "127.0.0.1", "2130706433": "127.0.0.1", "127.0.1": "127.0.0.1",
		"0x7f000001": "127.0.0.1", "4294967295": "255.255.255.255", "3232235777": "192.168.1.1", "0": "0.0.0.0",
		"127.65535": "127.0.255.255", "127.0.0.0377": "127.0.0.255",
		// not numbers to the C library: a name, so never loopback
		"08.0.0.1": "", "127.0.0.1.": "", "0x100000000": "", "4294967296": "", "127.0.0.256": "", "127.16777216": "",
		"256.0.0.1": "", "127..1": "", ".127.0.0.1": "", "127.0.0.1.1": "", "127.0.0.1.0": "", "0.0.0.0.0": "", "0x": "", "0x7f.0x": "", "1_27.0.0.1": "",
		"0b1.0.0.1": "", "0o177.0.0.1": "", "+127.0.0.1": "", "-1": "", "127.0.0.1 ": "", " 127.0.0.1": "", "": "",
		"127.0.0.1x": "", "0x7g.1": "", "１２７.0.0.1": "", "127.0.0.09": "",
	} {
		ip, ok := inetAton(host)
		if got := map[bool]string{true: ip.String(), false: ""}[ok]; got != want {
			t.Errorf("%q: %q, want %q", host, got, want)
		}
	}
}

func TestSafeHost(t *testing.T) {
	for host, ok := range map[string]bool{
		"auto": false, "/dev/cec0": false, "127.0.0.1": true, "127.250.250.250:8001": true, "::1": true, "[::1]": true, "[::1]:80": true,
		"::ffff:127.0.0.1": true,
		// loopback written as the C library reads numbers, and what only looks like it
		"127.1": true, "0177.0.0.1": true, "0x7f.1": true, "017700000001": true, "2130706433": true, "2130706433:80": true, "2130706433:080": false,
		"4294967295": false, "08.0.0.1": false, "127.0.0.1.": false, "0x100000000": false, "0177.0.0.1.": false,
		"tv": false, "localhost": false, "tv.local": false, "192.0.2.7": false, "192.0.2.7:80": false, "10.1": false, "3232235777": false,
		"0xc0a80101": false, "0177.1": true, "fe80::1": false, "[fe80::1%eth0]:80": false, "0.0.0.0": false, "$HOST": false, "cec0": false,
		// The ordinary seal also rejects hostnames with empty labels.
		"a..b": false, "..x": false, "-x": false, "a.b": false, "x-": false, "a-.b": false,
		"192.0.2.1/..": false, "x..@192.0.2.1": false, "192.0.2.1#..": false, "192.0.2.1:80..": false, "[::1]..": false,
		"a..b c": false,
	} {
		if err := ordinary.safeHost(host); (err == nil) != ok {
			t.Errorf("%q: %v", host, err)
		}
	}
}

func TestSafeSetting(t *testing.T) {
	for setting, ok := range map[string]bool{
		"BEAM_TV_den=lg 127.0.0.2 mac=02:00:00:00:00:01": true, "BEAM_TV_den=cec auto": true, "BEAM_TV_den=cec -x": true, "BEAM_TV=den": true,
		"BEAM_TV_KIND=lg": true, "LGTV_HOST=": true, "BEAM_SPEAKER_den=heos 127.0.0.9": true, "CEC_STUB_VERSION=6.0.2": true,
		"BEAM_TV_den=lg tv": false, "BEAM_SPEAKER_den=heos speaker": false, "BEAM_SONOS_den=arc": false, "BEAM_TV_HOST=tv": false,
		"SONOS_HOST=arc": false, "BEAM_TV_den=cec tv": false,
		// A TV's MAC may come from a setting before it: the host is still the line's own
		"BEAM_TV_den=lg 127.0.0.2 mac=$TV_MAC": true, "BEAM_TV_den=lg 127.0.0.2 mac=${TV_MAC}": true,
		"BEAM_TV_den=lg $TV_HOST mac=$TV_MAC": false, "BEAM_TV_den=lg 127.0.0.2 mac=$TV_MAC$X": false,
		"BEAM_TV_den=lg 127.0.0.2 name=$N": false, "BEAM_TV_den=lg 127.0.0.2 mac=`m`": false,
		"BEAM_TV_den=lg 127.0.0.2 mac=$(m)": false, "BEAM_SPEAKER_den=heos 127.0.0.9 mac=$M": false,
		"BEAM_TV_den=lg 127.0.0.2xmac=$M": false,
		"BEAM_SPEAKER_den=heos a..b":      false, "BEAM_SPEAKER_den=heos -x": false, "BEAM_SPEAKER_den=heos ..x": false,
		"BEAM_SPEAKER_den=musiccast a..b": false, "BEAM_SPEAKER_den=musiccast a..b zone=zone9": false,
	} {
		name, value, _ := strings.Cut(setting, "=")
		if err := ordinary.safeSetting(name, value); (err == nil) != ok {
			t.Errorf("%s: %v", setting, err)
		}
	}
}

func TestSafeSettings(t *testing.T) {
	for line, ok := range map[string]bool{
		`true&&BEAM_TV_HOST=mytv`:                false,
		`true&BEAM_TV_HOST=mytv`:                 false,
		`false||BEAM_TV_HOST=mytv`:               false,
		`true; BEAM_TV_den=dlna\ mytv`:           false,
		`true; BEAM_TV_den="dlna 127.0.0.1"mytv`: false,
		`true&&BEAM_TV_HOST=127.0.0.1`:           true,
		`true; BEAM_TV_den=dlna\ 127.0.0.1`:      true,
		`true; BEAM_TV_den='dlna 127.0.'0.1`:     true,
		// beam's log, saying where an address goes: an unquoted value ends where bash's word does
		"... beam ERROR [1] vol: exit 1 in 0.1s: set BEAM_TV_HOST=<tv ip> in /h/config (or run: rimokon setup)\n": true,
		"x BEAM_TV_HOST=>f\n": true, "x BEAM_TV_HOST=|f\n": true, "x BEAM_TV_HOST=&\n": true, "x BEAM_TV_HOST=(\n": true,
		"x BEAM_TV_HOST=192.0.2.7<f\n": false, "x BEAM_TV_HOST=tv|f\n": false, "x BEAM_TV_HOST=tv;f\n": false,
		"x BEAM_TV_HOST='<tv'\n": false,
	} {
		if err := ordinary.safeSettings(line); (err == nil) != ok {
			t.Errorf("%q: %v", line, err)
		}
	}
	// What bash, sourcing the config or what beam learned, can set a host with (#369): each
	// line sets BEAM_TV_HOST (or BEAM_TV_den) to mytv
	for line, ok := range map[string]bool{
		`BEAM_TV_HOST[0]=mytv`:                                false,
		`BEAM_TV_den[0]="dlna mytv"`:                          false,
		`eval "BEAM_TV_HOST=mytv"`:                            false,
		`eval 'BEAM_TV_HOST=mytv'`:                            false,
		`eval BEAM_TV_HOS''T=mytv`:                            false,
		`eval BEAM_TV_HOS\T=mytv`:                             false,
		`: ${BEAM_TV_HOST:=mytv}`:                             false,
		`printf -v BEAM_TV_HOST mytv`:                         false,
		`printf -v BEAM_TV_HO"ST" mytv`:                       false,
		`read -r BEAM_TV_HOST <<< mytv`:                       false,
		`declare -n R=BEAM_TV_HOST; R=mytv`:                   false,
		`declare -n R=BEAM_TV_HO''ST; R=mytv`:                 false,
		`for BEAM_TV_HOST in mytv; do :; done`:                false,
		`BEAM_TV_HOST[0]=127.0.0.1`:                           true,
		`BEAM_TV=den` + "\n" + `BEAM_TV_den="dlna 127.0.0.1"`: true,
		"# a comment\nBEAM_TV_HOST=127.0.0.1":                 true,
		// A subscript bash works out, a comment that ends in \, a # in a quoted value, an array
		`X[(BEAM_TV_HOST=3232235777)]=x`:         false,
		`X[i]=1`:                                 false,
		`X[0]=1`:                                 true,
		"# note \\\nprintf -v BEAM_TV_HOST mytv": false,
		"X=1 # note \\\nprintf -v BEAM_TV_HOST mytv": false,
		"X='\n#'; printf -v BEAM_TV_HOST mytv":       false,
		"X=\"\n#\"; printf -v BEAM_TV_HOST mytv":     false,
		`true; BEAM_TV_HOST=(mytv)`:                  false,
		`BEAM_TV_den=(dlna mytv)`:                    false,
		`X=a\;# ; printf -v BEAM_TV_HOST mytv`:       false,
		"# it's\nBEAM_TV_HOST=127.0.0.1":             true,
		"X='a # b'\nBEAM_TV_HOST=127.0.0.1":          true,
		// An array is set where a word is an assignment: at a command's start, after other
		// assignments, redirections, a reserved word, or declare and the like with options.
		// After a command's name it's an argument, and the ( a syntax error: no host is set
		`X=1 BEAM_TV_HOST=(mytv)`:               false,
		`{ BEAM_TV_HOST=(mytv); }`:              false,
		`>/dev/null BEAM_TV_HOST=(mytv)`:        false,
		`> /dev/null BEAM_TV_HOST=(mytv)`:       false,
		`2>&1 BEAM_TV_HOST=(mytv)`:              false,
		`declare -g BEAM_TV_HOST=(mytv)`:        false,
		`export BEAM_TV_HOST=(mytv)`:            false,
		`X="a b" BEAM_TV_HOST=(mytv)`:           false,
		`X='a;b c' BEAM_TV_HOST=(mytv)`:         false,
		`if true; then BEAM_TV_HOST=(mytv); fi`: false,
		`! BEAM_TV_HOST=(mytv)`:                 false,
		`time BEAM_TV_HOST=(mytv)`:              false,
		`f() { BEAM_TV_HOST=(mytv); }`:          false,
		`true && BEAM_TV_HOST=(mytv)`:           false,
		"X='a\nb c' BEAM_TV_HOST=(mytv)":        false,
		`x BEAM_TV_HOST=(`:                      true,
		`echo BEAM_TV_HOST=(a)`:                 true,
		`cat >f BEAM_TV_HOST=(a)`:               true,
		`command declare BEAM_TV_HOST=(a)`:      true,
	} {
		for _, name := range []string{"config", "learned"} {
			if err := sourced(t, name, line); (err == nil) != ok {
				t.Errorf("%s %q: %v", name, line, err)
			}
		}
	}
}

// sourced is what the seal says of a home whose config, or what beam learned, is text.
func sourced(t *testing.T, name, text string) error {
	home := t.TempDir()
	dir := filepath.Join(home, "config", "beam")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return ordinary.sealedFiles(home)
}

// An address is one however its characters are written.
func TestSafeInput(t *testing.T) {
	for text, ok := range map[string]bool{
		"127.0.0.1": true, "key up": true, "tv": true, "127.1.": true,
		"10.1": false, "10.1.": false, "10.1\v": false, "a\v10.1": false, "a\u00a010.1": false, "\uff11\uff10.1": false, "10\u30021": false, "10\u200b.1": false, "\u0661\u0660.1": false,
		"lg:tv": false, "lg\uff1atv": false, "lg:auto": false, "cec:auto": true, "hdmi:/dev/cec1": true, "cec:tv": false,
	} {
		if err := ordinary.safeInput(text); (err == nil) != ok {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestNumeric(t *testing.T) {
	for text, want := range map[string]string{
		"3232235777": "192.168.1.1", "0xc0a80101": "192.168.1.1", "10.1": "10.0.0.1", "192.168.257": "192.168.1.1", "0300.0250.1.1": "192.168.1.1",
		"127.1": "127.0.0.1",
		"20":    "", "0.5": "", "": "", "a.b": "", "1.": "", "300.1": "", "4294967296": "", "1.2.3.4.5": "", "-1": "",
	} {
		ip, ok := numeric(text)
		if got := ip.String(); ok != (want != "") || ok && got != want {
			t.Errorf("%q: %s, %t", text, got, ok)
		}
	}
}

// A result with a beam from elsewhere isn't one for go test to keep.
func TestMayBeCached(t *testing.T) {
	for _, c := range []struct {
		core, list string
		ok         bool
	}{{"", "", true}, {"", "/tmp/testlog.txt", true}, {"/x/beam", "", true}, {"/x/beam", "/tmp/testlog.txt", false}} {
		flags := flag.NewFlagSet("", flag.PanicOnError)
		flags.String("test.testlogfile", c.list, "")
		if err := mayBeCached(flags, c.core); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

// What's on loopback, and what only looks like an address, is let through.
func TestOnlyLoopback(t *testing.T) {
	for text, ok := range map[string]bool{
		"lg 127.250.250.250 mac=02:00:00:00:00:01 api_port=6466": true, "http://127.0.0.1:9": true, "::1": true, "[::1]:80": true,
		"7.1.1": true, "/dev/cec0": true, "12:30:45": true, "~/.local/bin": true,
		"lg 10.0.0.1": false, "heos:192.0.2.1:1255": false, "http://u@192.0.2.1/x": false, "a=0.0.0.0": false,
		"::ffff:192.0.2.1": false, "fe80::1%eth0": false, "1::2": false, "fe80:1::2": false, "lg:2001:db8:1::2": false, "::1:2001:db8::1": false, "tv.local": false, "http://TV.LOCAL.:80/": false, "lg:tv.local": false,
		"lg:fe80::1": false, "tv.lan:3000": false, "tv.home.arpa": false, "config.local/x": false, "02:00:00:00:00:01": true,
		// An LG TV's Home screen, as Beam notes what a TV showed: an app, never a host. Only it
		`{"living": {"com.limelight.webos": {"prev": "com.webos.app.home", "at": 1}}}`: true, "com.webos.app.home": true,
		"COM.WEBOS.APP.HOME": true, "tv.home": false, "app.home": false, "webos.app.home": false, "x.com.webos.app.home": false,
		"com.webos.app.home.local": false, "lg:com.webos.app.home": true,
	} {
		if err := ordinary.onlyLoopback(text); (err == nil) != ok {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestInstallAndStub(t *testing.T) {
	t.Parallel()
	h := New(t)
	h.Install("stand-in")
	h.Stub("say", `echo "$@"; echo no >&2; exit 3`)
	h.Script("stand-in; say a b").Wait().Want(3, "the stand-in\na b\n", "no\n")
}

// A stand-in ends at once, even in a test binary built with -race, whose runs would each
// wait a second as they end (GORACE's atexit_sleep_ms): ten adb calls, ten seconds.
func TestInstall_StandInsEndAtOnce(t *testing.T) {
	t.Parallel()
	h := New(t)
	h.Install("stand-in")
	start := time.Now()
	h.Script("for i in 1 2 3 4 5; do stand-in; done").Wait().Want(0, strings.Repeat("the stand-in\n", 5), "")
	if took := time.Since(start); took > 2500*time.Millisecond {
		t.Errorf("five runs of a stand-in took %v", took)
	}
}

// A home leaves room for a Unix socket in a folder in its TMPDIR, as beam peek's mpv has one:
// 104 bytes at most on macOS, whose own temporary folder is long.
func TestNew_RoomForASocket(t *testing.T) {
	t.Parallel()
	h := New(t)
	if p := h.Path("tmp", "lgtv-peek-1234567890", "mpv.sock"); len(p) >= 104 {
		t.Errorf("a socket in a folder in TMPDIR would be %d bytes: %s", len(p), p)
	}
}

// A check that should fail the test does.
func TestWhatFails(t *testing.T) {
	t.Parallel()
	h := New(t)
	r := h.Script(`printf 'a\n'; printf 'b' >&2; exit 2`).Wait()
	for _, c := range []struct {
		code     int
		out, err string
		ok       bool
	}{{2, "a\n", "b", true}, {1, "a\n", "b", false}, {2, "a", "b", false}, {2, "a\n", "b\n", false}} {
		if said := failures(t, h, func(n *Home) { r.t = n.t; r.Want(c.code, c.out, c.err) }); (said == "") != c.ok {
			t.Errorf("Want%+v said %q", c, said)
		}
		if said := failures(t, h, func(n *Home) { r.t = n.t; r.WantMatch(c.code, c.out, c.err) }); (said == "") != c.ok {
			t.Errorf("WantMatch%+v said %q", c, said)
		}
	}
}

// A step the rest of a test needs: when it didn't work, the test ends there, and what it had running
// is stopped as ever. When only its words are wrong, the test says so and goes on.
func TestDid(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, script string
		says         []string // of the failure, in this order; none when it's right
		goesOn       bool
	}{
		{"right", `printf 'a\n'; printf b >&2`, nil, true},
		{"other words", `printf 'c\n'; printf b >&2`, []string{`got exit 0, stdout "c\n"`, `want exit 0, stdout "a\n"`}, true},
		{"it failed, with the right words", `printf 'a\n'; printf b >&2; exit 3`, []string{`got exit 3, stdout "a\n"`, `want exit 0, stdout "a\n"`}, false},
		{"it failed", `echo why >&2; exit 1`, []string{`got exit 1, stdout ""`, `stderr "why\n"`, `want exit 0, stdout "a\n"`}, false},
	} {
		for as, did := range map[string]func(r *Result){
			"Did": func(r *Result) { r.Did("a\n", "b") }, "DidMatch": func(r *Result) { r.DidMatch(`[a]\n`, `b+`) },
		} {
			t.Run(c.name+", "+as, func(t *testing.T) {
				t.Parallel()
				r, goesOn := &recorder{TB: t}, false
				var running *Process
				done := make(chan struct{})
				go func() {
					defer close(done)
					h := New(r)
					running = h.Script("sleep 121")
					did(h.Script(c.script).Wait())
					goesOn = true
				}()
				<-done
				said := r.end()
				if running == nil { // nothing ran: New ended it, for want of a tool say
					if !t.Skipped() {
						t.Fatalf("the test never got to its steps: %q", said)
					}
					return
				}
				if goesOn != c.goesOn {
					t.Errorf("the test went on: %v, want %v", goesOn, c.goesOn)
				}
				if len(c.says) == 0 && said != "" || len(r.said) > 1 {
					t.Errorf("it said %q", said)
				}
				rest := said
				for _, want := range c.says {
					if as == "DidMatch" {
						want = strings.Replace(want, `want exit 0, stdout "a\n"`, `want exit 0, stdout like [a]\n`, 1)
					}
					_, after, ok := strings.Cut(rest, want)
					if !ok {
						t.Errorf("it said %q, without %q", said, want)
					}
					rest = after
				}
				if !running.Ended() {
					t.Error("what the test had running still is")
				}
			})
		}
	}
}

// A Ctrl-C in a loop ends it when the command in it dies of the signal, and not when the
// command ends well.
func TestScript_CtrlCInALoop(t *testing.T) {
	t.Parallel()
	for end, want := range map[string]struct {
		code int
		out  string
	}{"trap - INT; kill -INT $$": {-2, ""}, "exit 0": {0, "1 0\n2 0\n"}} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			h := New(t)
			h.Stub("wait-for-ctrl-c", "trap '"+end+"' INT; echo x >>\"$HOME/started\"; while :; do sleep 0.05; done")
			p := h.Script(`for i in 1 2; do wait-for-ctrl-c; echo "$i $?"; done`)
			for n := 1; n <= 2 && !p.hasEnded(); n++ {
				h.Until("the command to start", func() bool {
					b, _ := os.ReadFile(h.Path("started"))
					return len(b) >= 2*n || p.hasEnded()
				})
				// The shell running the loop goes on after a Ctrl-C only if it's waiting for the
				// command by then: a moment after the command has started, it is
				time.Sleep(150 * time.Millisecond)
				if !p.hasEnded() {
					p.signalGroup(syscall.SIGINT)
				}
				if want.code != 0 {
					break
				}
			}
			p.Wait().Want(want.code, want.out, "")
		})
	}
}

// A Ctrl-C typed in a script's terminal reaches what it runs, which ends by it, and the
// script with it; the terminal says so.
//
// The stub is one process that only a signal ends (#663). A shell looping on a short sleep
// lost the race now and then: a Ctrl-C that came as a sleep ended by itself left the stub's
// shell sure the sleep had handled it, so it went on, and the script waited on it.
func TestTerminal_CtrlCTypedInAScriptsTerminal(t *testing.T) {
	t.Parallel()
	h := New(t)
	h.Stub("wait-for-ctrl-c", "echo ready; exec sleep 600")
	tm := h.ScriptInTerminal(`for i in 1 2; do wait-for-ctrl-c; echo "went on: $?"; done`)
	tm.WaitFor("ready")
	tm.Type("\x03")
	if r := tm.End(); r.Code != 0 {
		t.Errorf("exit %d", r.Code)
	}
	if s := tm.Screen(); s != "ready\r\n^Cended -2\r\n" && s != "ready\r\nended -2\r\n" {
		t.Errorf("the terminal shows %q", s)
	}
}

// In a terminal beam leads, a Ctrl-C typed reaches it and what it runs, and so does a signal
// to its group.
func TestTerminal_CtrlCTypedInATerminalBeamLeads(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	for name, c := range map[string]struct {
		stop func(tm *Terminal)
		code int
		says string
	}{"Ctrl-C": {func(tm *Terminal) { tm.Type("\x03") }, 130, "child INT\r\n"},
		"SIGTERM": {func(tm *Terminal) { tm.SignalGroup(syscall.SIGTERM) }, 143, "child TERM\r\n"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := New(t)
			h.Stub("child", `trap 'echo child INT; exit' INT; trap 'echo child TERM; exit' TERM; echo ready; `+
				`while :; do sleep 0.05; done`)
			h.File("install/bin/beam", "#!/bin/sh\ntrap 'exit 130' INT\ntrap 'exit 143' TERM\nchild\n", 0o755)
			tm := h.LeadTerminal()
			tm.WaitFor("ready")
			c.stop(tm)
			tm.WantEnd(c.code)
			if s := tm.Screen(); !strings.HasSuffix(s, c.says) {
				t.Errorf("the terminal shows %q", s)
			}
		})
	}
}

func TestTerminal_ABeamLeaderThatLeavesEchoOff(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	h := New(t)
	stty, err := exec.LookPath("stty")
	Need(t, err == nil, "needs stty")
	h.must(os.Symlink(stty, h.Path("install/stty")))
	h.File("install/bin/beam", `#!/bin/sh
trap 'exit 130' INT
"$HOME/install/stty" -echo || exit
printf ready
read -r line
`, 0o755)
	tm := h.LeadTerminal()
	tm.WaitFor("ready")
	tm.Type("\x03")
	if r := tm.End(); r.Code != 130 {
		t.Fatalf("exit %d, want 130; the terminal shows %q", r.Code, tm.Screen())
	}
	if said := failures(t, h, func(n *Home) { tm.t = n.t; tm.WantEnd(130) }); !strings.Contains(said, "didn't put the terminal back") {
		t.Errorf("WantEnd said %q with echo left off", said)
	}
}

func TestTerminal_LeftInAnotherState(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		script string
		ok     bool
	}{"put back": {"exec 3<&0; s=$(stty -g); stty raw -echo; printf ready; stty \"$s\"; exit 4", true},
		"left raw": {"stty raw -echo; printf ready; exit 4", false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := New(t)
			stty, err := exec.LookPath("stty")
			Need(t, err == nil, "needs stty")
			h.must(os.Symlink(stty, h.Path("install/stty")))
			h.File("install/bin/beam", "#!/bin/sh\nPATH=$PATH:$HOME/install\n"+c.script+"\n", 0o755)
			tm := h.Terminal()
			tm.WaitFor("ready")
			tm.Wait()
			if said := failures(t, h, func(n *Home) { tm.t = n.t; tm.WantEnd(4) }); (said == "") != c.ok {
				t.Errorf("WantEnd said %q", said)
			}
		})
	}
}

// A file made in a home has the mode it was made with, whatever the umask: under 077 a key a
// test makes readable by its group must be, for doctor to find it. (Not in parallel: the umask
// is the process's.)
func TestHome_FileHasItsMode(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	h := New(t)
	for i, mode := range []os.FileMode{0o640, 0o604, 0o755, 0o600} {
		name := fmt.Sprintf("file%d", i)
		h.File(name, "x", mode)
		st, err := os.Stat(h.Path(name))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != mode {
			t.Errorf("made %v, it's %v", mode, st.Mode().Perm())
		}
	}
}

// A script's terminal is its session's, and on macOS the session's leader going takes it
// away (inappropriate ioctl for device): whether the script left it as it found it is the
// leader's to say, before it goes. Its side is closed here once the script has ended, as macOS
// leaves it.
func TestTerminal_AScriptLeftItInAnotherState(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		script string
		ok     bool
	}{"put back": {`s=$("$HOME/install/stty" -g); "$HOME/install/stty" raw -echo; printf ready; "$HOME/install/stty" "$s"; exit 4`, true},
		"left raw": {`"$HOME/install/stty" raw -echo; printf ready; exit 4`, false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := New(t)
			stty, err := exec.LookPath("stty")
			Need(t, err == nil, "needs stty")
			h.must(os.Symlink(stty, h.Path("install/stty")))
			tm := h.ScriptInTerminal(c.script)
			tm.WaitFor("ready")
			tm.End()
			tm.tty.Close() // gone, as on macOS
			if said := failures(t, h, func(n *Home) { tm.t = n.t; tm.WantEnd(0) }); (said == "") != c.ok {
				t.Errorf("WantEnd said %q", said)
			}
		})
	}
}

// killedRun is a test run of its own, for the test below to kill. It starts a process in its
// group and one that leaves for a session of its own, each holding its stdout, then waits.
func killedRun([]string) int {
	if code, ran := runInNamespace(); ran {
		return code
	}
	if err := setUp(Programs{"killed-run": killedRun}); err != nil {
		fmt.Println(err)
		return 1
	}
	env := append(os.Environ(), "HOME="+filepath.Join(run.root, "h1"))
	for _, attr := range []*syscall.SysProcAttr{{Setpgid: true}, {Setsid: true}} {
		p := exec.Command("sleep", "120")
		p.Env, p.SysProcAttr, p.Stdout = env, attr, os.Stdout
		if err := p.Start(); err != nil {
			fmt.Println(err)
			return 1
		}
		run.watchdog.started(p.Process.Pid)
	}
	fmt.Println(run.root)
	time.Sleep(2 * time.Minute)
	return 0
}

// What a run starts, and its folder, go when it's killed outright.
func TestAKilledRunLeavesNothing(t *testing.T) {
	t.Parallel()
	for name, kill := range map[string]func(pid int) int{"alone": func(pid int) int { return pid }, "with its group": func(pid int) int { return -pid }} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command(run.self)
			cmd.Args = []string{"killed-run"}
			cmd.Env = append(os.Environ(), "GITHUB_ACTIONS=true") // it has this run's network, if not its own
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			lines := bufio.NewReader(out)
			root, _ := lines.ReadString('\n')
			root = strings.TrimSpace(root)
			_, err = os.Stat(root)
			syscall.Kill(kill(cmd.Process.Pid), syscall.SIGKILL)
			if err != nil || !filepath.IsAbs(root) {
				t.Fatalf("the run said %q: %v", root, err)
			}
			closed := make(chan struct{})
			go func() { lines.ReadString(0); close(closed) }() // once nobody holds its stdout
			select {
			case <-closed:
			case <-time.After(30 * time.Second):
				t.Error("what the killed run started is still running")
			}
			if !wait(10*time.Second, func() bool { _, err := os.Stat(root); return os.IsNotExist(err) }) {
				t.Errorf("%s is still there", root)
			}
			cmd.Wait()
		})
	}
}

// A run killed as it wrote to the watchdog leaves it a line cut short.
func TestWatch_ALineCutShort(t *testing.T) {
	for _, text := range []string{"+", "+ 99999999", "x y z\n", "\n", "- 5\n+ 99999999 no such process"} {
		root := t.TempDir()
		if watch(root, strings.NewReader(text)); homed(root) != nil {
			t.Error("something is left")
		}
		if _, err := os.Stat(root); err == nil {
			t.Errorf("after %q the run's folder is still there", text)
		}
	}
}

// What fails a test once it has ended: something it left running, which is stopped, and a
// run of a tool that's gone.
func TestTheEndOfATest(t *testing.T) {
	t.Parallel()
	for script, want := range map[string]string{"true": "", "cectv status": "cectv status", "sleep 121 >/dev/null 2>&1 &": "sleep 121"} {
		t.Run(script, func(t *testing.T) {
			if strings.HasPrefix(script, "sleep") && runtime.GOOS != "linux" {
				t.Skip("macOS doesn't show another process's HOME")
			}
			t.Parallel()
			r := &recorder{TB: t}
			h := New(r)
			h.Script(script).Wait()
			if said := r.end(); want == "" && said != "" || !strings.Contains(said, want) {
				t.Errorf("it said %q", said)
			}
			if left := homed(h.Dir); len(left) > 0 {
				t.Errorf("still running: %v", left)
			}
			if _, err := os.Stat(h.Dir); err == nil {
				t.Errorf("%s is still there", h.Dir)
			}
		})
	}
}

func TestLoopback(t *testing.T) {
	t.Parallel()
	if host := Loopback(t, 3000, 3001); !net.ParseIP(host).IsLoopback() {
		t.Error(host)
	}
}

// With only 127.0.0.1 (macOS), a test that has it and asks again, itself or in a subtest,
// would wait for its own turn forever, and every test that asks after it with it. It fails
// at once and says why. Another test still waits for the turn, and has it after.
func TestLoopback_AskedAgainInTheSameTest(t *testing.T) {
	t.Parallel()
	lock := filepath.Join(t.TempDir(), "lock") // not the run's: another run may have it
	ports := []int{FreePort(t)}                // a TV's own, as it were: one with none needs no turn
	held := &recorder{TB: t}
	if host := loopback(held, true, lock, ports); host != "127.0.0.1" {
		t.Fatal(host)
	}
	ended := false
	defer func() {
		if !ended {
			held.end()
		}
	}()
	refused := t.Name() + " already has 127.0.0.1, and would wait for its own turn forever: " + TwoSimulators
	for _, c := range []struct {
		name string
		as   testing.TB
	}{{"itself", held}, {"a subtest", named{t, t.Name() + "/pair"}}} {
		r := &recorder{TB: c.as}
		if done := asks(r, lock, ports, 10*time.Second); !done {
			t.Fatalf("%s: it waited for its own turn", c.name)
		}
		if said := r.end(); said != refused {
			t.Errorf("%s: it said %q", c.name, said)
		}
	}
	other := &recorder{TB: named{t, t.Name() + "Too"}}
	defer other.end()
	if asks(other, lock, ports, time.Second) {
		t.Fatalf("another test didn't wait for its turn; it said %q", other.said)
	}
	held.end()
	ended = true
	if !asks(other, lock, ports, 10*time.Second) {
		t.Fatal("another test didn't have the turn after")
	}
	if len(other.said) > 0 {
		t.Errorf("another test had the turn, and it said %q", other.said)
	}
}

// A simulator on random ports can't clash with another on 127.0.0.1, so with only that address
// it takes no turn: not while another test has it, nor in the test that has it.
func TestLoopback_NoPortsNoTurn(t *testing.T) {
	t.Parallel()
	lock := filepath.Join(t.TempDir(), "lock")
	held := &recorder{TB: t}
	loopback(held, true, lock, []int{FreePort(t)})
	defer held.end()
	for _, as := range []testing.TB{named{t, t.Name() + "Too"}, held} {
		r := &recorder{TB: as}
		if !asks(r, lock, nil, 10*time.Second) {
			t.Fatalf("%s waited for a turn", as.Name())
		}
		if said := r.end(); said != "" {
			t.Errorf("%s: it said %q", as.Name(), said)
		}
	}
}

// With a network of its own a run has 127.0.0.1 to itself, and doesn't wait for another run, which
// can't clash with it. Without one (macOS), all of this user's runs take turns.
func TestLoopback_ATurnIsForOneNetwork(t *testing.T) {
	t.Parallel()
	for _, own := range []bool{true, false} {
		folder, ports := t.TempDir(), []int{FreePort(t)}
		lock := func(name string) string {
			root := filepath.Join(folder, name)
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			return turnsLock(root, own)
		}
		held := &recorder{TB: t}
		loopback(held, true, lock("one"), ports)
		for _, run := range []string{"one", "two"} {
			r := &recorder{TB: named{t, t.Name() + run}}
			if at, want := asks(r, lock(run), ports, time.Second), own && run == "two"; at != want {
				t.Errorf("own network %v: run %s had 127.0.0.1 while run one did: %v, want %v", own, run, at, want)
			}
			held.end()
			if !asks(r, lock(run), ports, 10*time.Second) {
				t.Fatalf("own network %v: run %s never had its turn", own, run)
			}
			if said := r.end(); said != "" {
				t.Errorf("own network %v: run %s said %q", own, run, said)
			}
			held = &recorder{TB: t}
			loopback(held, true, lock("one"), ports)
		}
		held.end()
	}
}

// named is t, by another name.
type named struct {
	testing.TB
	name string
}

func (n named) Name() string { return n.name }

var asking sync.Map // the recorders whose loopback hasn't returned, and the channel it closes

// asks is whether r's request for 127.0.0.1 with ports (taking turns on lock), made now or
// before, has ended within wait.
func asks(r *recorder, lock string, ports []int, wait time.Duration) bool {
	done := make(chan struct{})
	if was, ok := asking.LoadOrStore(r, done); ok {
		done = was.(chan struct{})
	} else {
		go func() {
			defer close(done)
			loopback(r, true, lock, ports)
		}()
	}
	select {
	case <-done:
		return true
	case <-time.After(wait):
		return false
	}
}

// A process that another test starts just then must not be left holding a port that Loopback
// looked at: the simulator would find it taken.
func TestLoopback_WhileOthersStartPrograms(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	var starting sync.WaitGroup
	for range 4 {
		starting.Add(1)
		go func() {
			defer starting.Done()
			for {
				select {
				case <-done:
					return
				default:
					exec.Command("true").Run()
				}
			}
		}()
	}
	defer starting.Wait()
	defer close(done)
	if OneLoopback() {
		Loopback(t, 3000) // one turn's worth: the next is this test's end
		return
	}
	for range 300 {
		host := Loopback(t, 3000, 3001, 1900)
		for _, port := range []int{3000, 3001, 1900} {
			l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
			if err != nil {
				t.Fatal(err)
			}
			l.Close()
		}
	}
}

// How many tests run at once: what go test is told, or else few here and more on CI.
func TestHowManyRunAtOnce(t *testing.T) {
	onCI := max(16, runtime.GOMAXPROCS(0))
	for _, c := range []struct {
		args []string
		ci   bool
		want int
	}{{nil, false, 4}, {nil, true, onCI}, {[]string{"-test.parallel=3"}, false, 3}, {[]string{"-test.parallel=3"}, true, 3}} {
		flags := flag.NewFlagSet("", flag.ContinueOnError)
		n := flags.Int("test.parallel", runtime.GOMAXPROCS(0), "")
		if err := flags.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		if setAtOnce(flags, c.ci); *n != c.want {
			t.Errorf("given %q, on CI %v: %d at once, want %d", c.args, c.ci, *n, c.want)
		}
	}
}

// Where a run can't have a network of its own: what it does instead.
func TestWithoutNamespace(t *testing.T) {
	for _, c := range []struct {
		need, github string
		code         int
		ran          bool
	}{
		{"", "true", 0, false}, // on, held by the seal
		{"0", "true", 0, false},
		{"1", "true", 1, true},
		{"1", "", 1, true},
	} {
		t.Setenv(needVar, c.need)
		t.Setenv("GITHUB_ACTIONS", c.github)
		if code, ran := withoutNamespace(); code != c.code || ran != c.ran {
			t.Errorf("%+v: exit code %d, ended %t", c, code, ran)
		}
	}
	// Told by what started it: here, a command of ours. (In a process of its own, as go test would
	// take what it prints for this run's.)
	t.Setenv("GITHUB_ACTIONS", "")
	for _, c := range []struct {
		need, pattern string
		code          int
	}{{"", "./...", 0}, {"", "./internal/contract/...", 1}, {"", "./internal/contract/cec", 1}, {"0", "./internal/contract/cec", 0}} {
		cmd := exec.Command("bash", "-c", `"$0"; exit $?`, run.self, "test", "-race", c.pattern)
		cmd.Env = append(os.Environ(), stands+"=without-network", needVar+"="+c.need)
		out, err := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != c.code || !strings.Contains(string(out), "push a draft PR") ||
			strings.Contains(string(out), "\ntesting: warning: no tests to run\n") != (c.code == 0) {
			t.Errorf("%s=%s go test %s: %v, and it said %q", needVar, c.need, c.pattern, err, out)
		}
	}
}

// A process that SIGKILL takes a while to end (a loaded runner): the test's end waits for it
// to go, so nothing of the home is left running after it (#324). Not parallel: kill is the
// package's, so nothing else may run meanwhile.
func TestTheEndOfATest_ASlowDeath(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS doesn't show another process's HOME")
	}
	ignored := 0
	kill = func(p *os.Process) error {
		if ignored < 15 { // 15 rounds of 20 ms, about 300 ms: past the 10 rounds of before
			ignored++
			return nil // said, not yet done
		}
		return p.Kill()
	}
	defer func() { kill = func(p *os.Process) error { return p.Kill() } }()
	r := &recorder{TB: t}
	h := New(r)
	h.Script("sleep 121 >/dev/null 2>&1 &").Wait()
	if said := r.end(); strings.Count(said, "sleep 121") != 1 {
		t.Errorf("it said %q", said)
	}
	if left := homed(h.Dir); len(left) > 0 {
		t.Errorf("still running: %v", left)
	}
	if _, err := os.Stat(h.Dir); err == nil {
		t.Errorf("%s is still there", h.Dir)
	}
}

// A process still starting as its test ends: the script has gone, and what it put in the
// background is in its exec, where /proc shows its environment empty (or cut short) for a
// moment. The end waits to see whose it is, and stops it (#394). Not parallel: environ is the
// package's.
func TestTheEndOfATest_AProcessStillStarting(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS doesn't show another process's HOME")
	}
	r := &recorder{TB: t}
	h := New(r)
	h.Script("sleep 122 >/dev/null 2>&1 & echo $! >'" + h.Path("sleep.pid") + "'").Wait()
	b, err := os.ReadFile(h.Path("sleep.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	looks := 0
	environ = func(p int) ([]byte, error) {
		if p == pid && looks < 10 { // in its exec for 10 looks: about 200 ms
			looks++
			return nil, nil
		}
		return readEnviron(p)
	}
	defer func() { environ = readEnviron }()
	if said := r.end(); strings.Count(said, "sleep 122") != 1 {
		t.Errorf("it said %q", said)
	}
	if left := homed(h.Dir); len(left) > 0 {
		t.Errorf("still running: %v", left)
	}
	if looks < 10 {
		t.Errorf("looked at it %d times while it started", looks)
	}
}

// A process with no environment at all, outside the home: just started, it can't be told
// from one in its exec, and the end waits for it no longer than its grace; older than an exec
// takes, it adds no wait. Either way the end says nothing of it and leaves it running. Not
// parallel: age is the package's, and no other test's end is to wait for it.
func TestTheEndOfATest_AProcessWithoutEnvironment(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS doesn't show another process's HOME")
	}
	// sleep by its path, with an empty environment: not env -i, which looks sleep up in /bin
	// and /usr/bin, where the Nix build has no sleep
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	other := &exec.Cmd{Path: sleep, Args: []string{"sleep", "123"}, Env: []string{}}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { other.Process.Kill(); other.Wait() }()
	if !wait(5*time.Second, func() bool { return cmdline(other.Process.Pid) == "sleep 123" }) {
		t.Fatal("sleep didn't start")
	}
	defer func() { age = sinceStart }()
	for _, c := range []struct {
		what   string
		old    bool
		within time.Duration
	}{{"just started", false, 5 * time.Second}, {"an hour old", true, time.Second}} {
		age = func(pid int) time.Duration {
			if pid == other.Process.Pid && c.old {
				return time.Hour
			}
			return sinceStart(pid)
		}
		r := &recorder{TB: t}
		New(r)
		began := time.Now()
		if said := r.end(); said != "" {
			t.Errorf("%s: it said %q", c.what, said)
		}
		if took := time.Since(began); took > c.within {
			t.Errorf("%s: the end took %v", c.what, took)
		}
		if !aRunningProgram(other.Process.Pid) {
			t.Fatalf("%s: it stopped a process that isn't the home's", c.what)
		}
	}
}

// Whose a process is, from its environment as /proc shows it: whole, or cut short or empty
// as it is for a moment in an exec (#394). Not parallel: environ is the package's.
func TestHomeIn(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS has no /proc")
	}
	zombie := exec.Command("true")
	if err := zombie.Start(); err != nil {
		t.Fatal(err)
	}
	defer zombie.Wait()
	if !wait(5*time.Second, func() bool {
		stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", zombie.Process.Pid))
		return strings.Contains(string(stat), ") Z ")
	}) {
		t.Fatal("true didn't end")
	}
	defer func() { environ, age = readEnviron, sinceStart }()
	for _, c := range []struct {
		env      string
		pid      int // whose stat is read: this test's, running, or a zombie
		in, sure bool
		old      bool // started longer ago than an exec takes
	}{
		{"HOME=/h\x00", os.Getpid(), true, true, false},
		{"A=1\x00HOME=/h/x\x00B=2\x00", os.Getpid(), true, true, false},
		{"HOME=/hx\x00", os.Getpid(), false, true, false},
		{"HOME=/e\x00", os.Getpid(), false, true, false},
		{"A=1\x00", os.Getpid(), false, true, false}, // whole, without a HOME
		{"HOME=/h\x00A=", os.Getpid(), true, true, false},
		{"A=1\x00HOME=/h", os.Getpid(), false, false, false}, // HOME=/hx, cut short
		{"A=1\x00HO", os.Getpid(), false, false, false},
		{"", os.Getpid(), false, false, false}, // in its exec
		{"", os.Getpid(), false, true, true},   // without an environment, long since started
		{"A=1\x00HOME=/h", os.Getpid(), false, true, true},
		{"", zombie.Process.Pid, false, true, false},
	} {
		environ = func(int) ([]byte, error) { return []byte(c.env), nil }
		age = func(int) time.Duration {
			if c.old {
				return time.Hour
			}
			return 0
		}
		if in, sure := homeIn(c.pid, "/h"); in != c.in || sure != c.sure {
			t.Errorf("%q (pid %d, old %t): in %t, sure %t", c.env, c.pid, c.old, in, sure)
		}
	}
	environ = func(int) ([]byte, error) { return nil, os.ErrPermission } // another user's
	if in, sure := homeIn(os.Getpid(), "/h"); in || !sure {
		t.Errorf("unreadable: in %t, sure %t", in, sure)
	}
}

// How long ago a process started, as /proc has it: a sleep started 300 ms ago, about that.
func TestSinceStart(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("macOS has no /proc")
	}
	sleep := exec.Command("sleep", "124")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { sleep.Process.Kill(); sleep.Wait() }()
	time.Sleep(300 * time.Millisecond)
	if ago := sinceStart(sleep.Process.Pid); ago < 200*time.Millisecond || ago > 3*time.Second {
		t.Errorf("started %v ago", ago)
	}
	if ago := sinceStart(1 << 30); ago != 0 {
		t.Errorf("one that isn't there started %v ago", ago)
	}
}

// Which processes can be in an exec: a program running, not a zombie, the kernel's or one gone.
func TestARunningProgram(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("macOS has no /proc")
	}
	if !aRunningProgram(os.Getpid()) {
		t.Error("this test isn't running")
	}
	zombie := exec.Command("true")
	if err := zombie.Start(); err != nil {
		t.Fatal(err)
	}
	defer zombie.Wait()
	if !wait(5*time.Second, func() bool { return !aRunningProgram(zombie.Process.Pid) }) {
		t.Error("a zombie is running")
	}
	if aRunningProgram(1 << 30) {
		t.Error("a process that isn't there is running")
	}
	// The kernel's threads, where this run can see them (not in a PID namespace of its own)
	if stat, err := os.ReadFile("/proc/2/stat"); err == nil && strings.Contains(string(stat), "(kthreadd)") && aRunningProgram(2) {
		t.Error("kthreadd is running")
	}
}

// A folder a test made read-only (a config beam can't write) is removed with the rest.
func TestTheEndOfATest_AReadOnlyFolder(t *testing.T) {
	t.Parallel()
	r := &recorder{TB: t}
	h := New(r)
	h.File("config/beam/config.toml", "default = 'x'\n", 0o400)
	if err := os.Chmod(h.Path("config/beam"), 0o500); err != nil {
		t.Fatal(err)
	}
	if said := r.end(); said != "" {
		t.Errorf("it said %q", said)
	}
	if _, err := os.Stat(h.Dir); err == nil {
		os.Chmod(h.Path("config/beam"), 0o700)
		os.RemoveAll(h.Dir)
		t.Errorf("%s was still there", h.Dir)
	}
}

func TestTOMLSealRejectsUnresolvedDeviceNames(t *testing.T) {
	for text, safe := range map[string]bool{
		"[tv.box]\nhost = '192.0.2.7'\ninvalid = true":                         false,
		"[tv.box]\nhost = 'outside.invalid'\ninvalid = true":                   false,
		"[tv.box]\nhost = 'outside.local'\ninvalid = [":                        false,
		"[tv.box]\nhost = '127.0.0.1'\ninvalid = [":                            true,
		"[tv.box]\nkind = 'lg'\nhost = '127.0.0.1'":                            true,
		"[library.home]\nkind = 'plex'\nurl = 'http://127.0.0.1:4567'":         true,
		"[tv.box]\nkind = 'lg'\nhost = 'outside.local'":                        false,
		"tv.box.kind = 'lg'\ntv.box.host = 'outside.invalid'":                  false,
		"[tv.desk]\nkind = 'lg'\nhost = 'outside.invalid'":                     false,
		"[tv.desk]\nkind = 'lg'\nhost = '127.0.0.1'":                           true,
		"[speaker.first]\nkind = 'sonos'\nhost = 'outside.invalid'":            false,
		"[library.movies]\nkind = 'plex'\nurl = 'http://outside.invalid:4567'": false,
		"[environment]\nLGTV_HOST='outside.invalid'":                           false,
	} {
		if err := sourced(t, "config.toml", text); (err == nil) != safe {
			t.Errorf("%s: %v", text, err)
		}
	}
}

// Every name controlled by the seal must be refused in the environment table,
// even when another setting is invalid or the forbidden value has the wrong type.
func TestTOMLSealRejectsSealedEnvironmentNames(t *testing.T) {
	for _, name := range strings.Split(sealedNames, "|") {
		t.Run(name, func(t *testing.T) {
			for _, text := range []string{
				"[environment]\n" + name + " = 'fixture'",
				"invalid = true\n[environment]\n" + name + " = 'fixture'",
				"[environment]\n" + name + " = false",
				"environment." + name + " = 'fixture'",
				"environment = { " + name + " = 'fixture' }",
				"[environment]\n" + name + " = 'fixture'\ninvalid = [",
				"environment." + name + " = 'fixture'\ninvalid = [",
				"[environment]\n\"" + name + "\" = 'fixture'\ninvalid = [",
			} {
				err := sourced(t, "config.toml", text)
				if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "use With") {
					t.Errorf("%q: expected sealed-name refusal, got %v", text, err)
				}
			}
		})
	}
	if err := sourced(t, "config.toml", "[environment]\nOTHER = 'fixture'"); err != nil {
		t.Fatalf("unrelated environment setting refused: %v", err)
	}
}

func TestTOMLSealWithAnAliasedScratchRoot(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	home := filepath.Join(real, "home")
	if err := os.MkdirAll(filepath.Join(home, "config", "beam"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "config", "beam", "config.toml")
	if err := os.WriteFile(path, []byte("[tv.box]\nkind = 'lg'\nhost = '127.0.0.1'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	if err := ordinary.sealedFiles(filepath.Join(alias, "home")); err != nil {
		t.Fatalf("scratch root with an aliased parent: %v", err)
	}
}
