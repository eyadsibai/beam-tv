//go:build linux || darwin

package contract

// The harness's own promises: no run can reach you or your TVs, nothing outlives the test
// run, and a check that should fail does.

import (
	"bufio"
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
)

func TestMain(m *testing.M) {
	Main(m, Programs{"killed-run": killedRun, "stand-in": func([]string) int { fmt.Println("the stand-in"); return 0 }})
}

// recorder is a test whose failures are noted, not failures.
type recorder struct {
	testing.TB
	said []string
	ends []func()
}

// Cleanup keeps what it's given for end.
func (r *recorder) Cleanup(f func()) { r.ends = append(r.ends, f) }

// end is the noted test's end: its clean-ups, and what they said.
func (r *recorder) end() string {
	for _, f := range slices.Backward(r.ends) {
		f()
	}
	return strings.Join(r.said, "\n")
}

func (r *recorder) Errorf(format string, args ...any) {
	r.said = append(r.said, fmt.Sprintf(format, args...))
}
func (r *recorder) Fatal(args ...any)                 { r.Errorf("%s", fmt.Sprint(args...)); runtime.Goexit() }
func (r *recorder) Fatalf(format string, args ...any) { r.Errorf(format, args...); runtime.Goexit() }

// failures is what do says when it's given h with its test's failures noted.
func failures(t *testing.T, h *Home, do func(h *Home)) string {
	r := &recorder{TB: t}
	noted := *h
	noted.t = r
	done := make(chan struct{})
	go func() {
		defer close(done)
		do(&noted)
	}()
	<-done
	return r.end()
}

// What a run is given is the home's, whatever the run of the tests was started with.
func TestARunGetsNothingOfYours(t *testing.T) {
	for k, v := range map[string]string{"DISPLAY": ":77", "WAYLAND_DISPLAY": "wayland-77", "LGTV_HOST": "127.0.0.77",
		"BEAM_TV": "yours", "HOME": "/home/yours", "SSH_AUTH_SOCK": "/run/yours", "BEAM_NO_DISCOVERY": "0"} {
		t.Setenv(k, v)
	}
	h := New(t)
	r := h.Script("env; command -v systemctl hyprctl adb curl cec-client pkill; exit 0").Wait()
	want := []string{"BEAM_NO_DISCOVERY=1", "DBUS_SESSION_BUS_ADDRESS=unix:path=" + h.Dir + "/run/bus",
		"DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + h.Dir + "/run/bus", "HOME=" + h.Dir, "HTTPS_PROXY=" + deadProxy,
		"HTTP_PROXY=" + deadProxy, "LANG=C.UTF-8", "PATH=" + h.Dir + "/bin", "PYTHONDONTWRITEBYTECODE=1",
		"TMPDIR=" + h.Dir + "/tmp", "XDG_CACHE_HOME=" + h.Dir + "/cache", "XDG_CONFIG_HOME=" + h.Dir + "/config",
		"XDG_DATA_HOME=" + h.Dir + "/share", "XDG_RUNTIME_DIR=" + h.Dir + "/run", "XDG_STATE_HOME=" + h.Dir + "/state",
		"http_proxy=" + deadProxy, "https_proxy=" + deadProxy}
	if !InGo() {
		want = append(want, "BEAM_NO_CORE=1")
	}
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
			h.must(os.Symlink(outside, h.Path("state")))
			return h
		}, "XDG_STATE_HOME is"},
		"PATH":        {func(h *Home) *Home { return h.With("PATH=" + h.Path("bin") + ":/usr/bin") }, "PATH is"},
		"session bus": {func(h *Home) *Home { return h.With("DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1/bus") }, "DBUS_SESSION_BUS_ADDRESS"},
		"two buses": {func(h *Home) *Home {
			return h.With("DBUS_SESSION_BUS_ADDRESS=unix:path=" + h.Path("run/bus") + ";unix:path=/b")
		}, "DBUS_SESSION_BUS_ADDRESS"},
		"system bus":    {func(h *Home) *Home { return h.With("DBUS_SYSTEM_BUS_ADDRESS=") }, "DBUS_SYSTEM_BUS_ADDRESS"},
		"desktop":       {func(h *Home) *Home { return h.With("HYPRLAND_INSTANCE_SIGNATURE=x") }, "HYPRLAND_INSTANCE_SIGNATURE is set"},
		"discovery":     {func(h *Home) *Home { return h.With("BEAM_NO_DISCOVERY=0") }, "would search the network"},
		"a TV's":        {func(h *Home) *Home { return h.With("LGTV_HOST=192.0.2.7") }, "LGTV_HOST: 192.0.2.7 isn't"},
		"a web proxy":   {func(h *Home) *Home { return h.With("https_proxy=http://192.0.2.7:8080") }, "https_proxy: 192.0.2.7 isn't"},
		"a .local name": {func(h *Home) *Home { return h.With("LGTV_HOST=LGwebOSTV.local") }, "looked up on the local network"},
		"an IPv6 one":   {func(h *Home) *Home { return h.With("LGTV_HOST=[fe80::1%eth0]:3000") }, "isn't a loopback address"},
		"the config": {func(h *Home) *Home {
			h.Config("BEAM_TV=den", `BEAM_TV_den="lg 192.0.2.7 mac=02:00:00:00:00:01"`)
			return h
		}, "192.0.2.7 isn't a loopback address"},
		"what beam has learned": {func(h *Home) *Home {
			h.File("config/beam/learned", "BEAM_TV_den='lg 192.0.2.7'\n", 0o600)
			return h
		}, "192.0.2.7 isn't a loopback address"},
		"a real program": {func(h *Home) *Home {
			ls, err := exec.LookPath("ls")
			h.must(err)
			h.must(os.Symlink(ls, h.Path("bin/systemctl")))
			return h
		}, "systemctl on the PATH is the real one"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := New(t)
			bad := c.spoil(h)
			for way, start := range map[string]func(h *Home){
				"Beam":     func(h *Home) { h.Beam("status") },
				"Start":    func(h *Home) { h.Start("status") },
				"Terminal": func(h *Home) { h.Terminal("remote") },
				"Script":   func(h *Home) { h.Script("beam status") },
			} {
				if said := failures(t, bad, start); !strings.Contains(said, c.says) || !strings.Contains(said, "wasn't run") {
					t.Errorf("%s said %q, want %q", way, said, c.says)
				}
			}
			if _, err := os.Stat(h.Path("core-runs")); err == nil {
				t.Error("beam ran")
			}
		})
	}
	t.Run("an argument", func(t *testing.T) {
		if said := failures(t, New(t), func(h *Home) { h.Beam("-t", "lg:192.0.2.7", "status") }); !strings.Contains(said, "wasn't run") {
			t.Errorf("it said %q", said)
		}
	})
}

// What's on loopback, and what only looks like an address, is let through.
func TestOnlyLoopback(t *testing.T) {
	for text, ok := range map[string]bool{
		"lg 127.250.250.250 mac=02:00:00:00:00:01 api_port=6466": true, "http://127.0.0.1:9": true, "::1": true, "[::1]:80": true,
		"7.1.1": true, "/dev/cec0": true, "12:30:45": true, "~/.local/bin": true,
		"lg 10.0.0.1": false, "heos:192.0.2.1:1255": false, "http://u@192.0.2.1/x": false, "a=0.0.0.0": false,
		"::ffff:192.0.2.1": false, "fe80::1%eth0": false, "tv.local": false, "http://TV.LOCAL.:80/": false,
	} {
		if err := onlyLoopback(text); (err == nil) != ok {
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
			h.must(os.Symlink(stty, h.Path("stty")))
			h.File("install/bin/beam", "#!/bin/sh\nPATH=$PATH:$HOME\n"+c.script+"\n", 0o755)
			tm := h.Terminal()
			tm.WaitFor("ready")
			tm.Wait()
			if said := failures(t, h, func(n *Home) { tm.t = n.t; tm.WantEnd(4) }); (said == "") != c.ok {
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
	if host := Loopback(t, 3000, 3001); onlyLoopback(host) != nil {
		t.Error(host)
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
	if runtime.GOOS != "linux" {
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
