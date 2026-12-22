package caster

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const (
	gone  = "its install is gone"
	newer = "it's from another install of cast"
)

func outOfDate(why string) string {
	return "cast: the background service is out of date (" + why + "); it restarts at the next `cast play` or `cast add`\n"
}

// install puts a copy of this cast in the home, which an upgrade can then change.
func (h *home) install() {
	h.Helper()
	data, err := os.ReadFile(h.exe)
	if err != nil {
		h.Fatal(err)
	}
	h.exe = h.path("bin/beam")
	if err := program(h.exe, data); err != nil {
		h.Fatal(err)
	}
}

// program writes one to run. A test beside this one that starts something meanwhile would give it
// the open file, and the system runs no file that's open for writing.
func program(path string, data []byte) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(path, data, 0o755)
}

// upgrade puts another build in its place, as a package does: a new file, under the same name.
func (h *home) upgrade() {
	h.Helper()
	data, err := os.ReadFile(h.exe)
	if err == nil {
		err = program(h.exe+".new", append(data, "upgraded"...))
	}
	if err == nil {
		err = os.Rename(h.exe+".new", h.exe)
	}
	if err != nil {
		h.Fatal(err)
	}
}

func TestAnUpgrade(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.install()
	a, b := h.path("a.mp4"), h.path("b.mp4")
	h.ok("", "play", a)
	pid := h.pid()
	h.upgrade()

	// While it plays, only a new video replaces it
	h.ok(outOfDate(newer), "pause")
	h.ok(outOfDate(newer)+"paused  3:20 / 10:00\n▶  1. a.mp4\n", "status")
	time.Sleep(300 * time.Millisecond)
	if h.pid() != pid {
		t.Fatal("it was stopped in the middle of a video")
	}
	h.ok("cast: restarting the background service ("+newer+")\n", "play", b)
	if p := h.pid(); p == pid || p == 0 {
		t.Error("it wasn't replaced")
	}
	h.ok("playing  3:20 / 10:00\n▶  1. b.mp4\n", "status")

	// Only its time is another: the same
	if err := os.Chtimes(h.exe, time.Time{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	h.ok(outOfDate(newer), "pause")

	// Idle, it's replaced without a word, or ends by itself
	h.ok(outOfDate(newer), "stop")
	h.until("the old one's end", func() bool { return h.pid() == 0 })
	if !strings.Contains(h.log(), "this install of cast is gone or was upgraded; exiting") {
		t.Error(h.log())
	}
	h.ok("", "resync")
	pid = h.pid()
	if err := os.Remove(h.exe); err != nil {
		t.Fatal(err)
	}
	h.until("its end once its install is gone", func() bool { return h.pid() == 0 })
}

// fake is a service of another kind on the socket: what it was asked, and what it answers.
type fake struct {
	asked chan string
	l     net.Listener
}

func (h *home) fake(answer func(cmd string) string) *fake {
	h.Helper()
	if err := os.MkdirAll(h.run, 0o700); err != nil {
		h.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(h.run, "control.sock"))
	if err != nil {
		h.Fatal(err)
	}
	f := &fake{asked: make(chan string, 20), l: l}
	h.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 4096)
				n, _ := c.Read(buf)
				if n == 0 {
					return
				}
				v, _ := py.Load(buf[:n])
				cmd := text(py.AsObject(v).Get("cmd"))
				if cmd != "hello" {
					f.asked <- strings.TrimSpace(string(buf[:n]))
				}
				if cmd == "quit" {
					l.Close()
					return
				}
				io.WriteString(c, answer(cmd))
			}()
		}
	}()
	return f
}

func TestTheOtherServices(t *testing.T) {
	t.Parallel()
	const quit = `{"cmd": "quit", "args": [], "opts": {}}`
	state := func(s string) string { return `"state": "` + s + `"` }
	for _, c := range []struct {
		name, hello string
		args        []string
		says        string
		asked       []string
		kept        bool
	}{
		{"from before hello", `{"error": "unknown command 'hello'", "state": {"state": "idle"}}`, []string{"next"}, "", []string{quit}, false},
		{"from before hello, and playing", `{"error": "unknown command 'hello'", "state": {"state": "playing"}}`, []string{"pause"}, outOfDate(newer),
			[]string{`{"cmd": "pause", "args": [], "opts": {}}`}, true},
		{"its install is gone", `{"ok": true, "script": "/nonexistent/cast", "build": "0", ` + state("paused") + `}`, []string{"pause"}, outOfDate(gone),
			[]string{`{"cmd": "pause", "args": [], "opts": {}}`}, true},
		{"one that says more than this client knows", `{"ok": true, "script": "/nonexistent/cast", "build": "0", ` + state("playing") + `, "new": {"a": [1]}}`,
			[]string{"stop"}, outOfDate(gone), []string{`{"cmd": "stop", "args": [], "opts": {}}`}, true},
		{"with a state this client doesn't know", `{"ok": true, "script": "/nonexistent/cast", "build": "0", ` + state("rewinding") + `}`, []string{"stop"}, "",
			[]string{quit}, false},
		{"one that isn't a service", "nonsense\n", []string{"stop"}, "", []string{quit}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHome(t)
			f := h.fake(func(cmd string) string {
				if cmd == "hello" {
					return c.hello + "\n"
				}
				return `{"ok": true, "state": {"state": "idle", "new": 1}, "new": 2}` + "\n"
			})
			h.ok(c.says, c.args...)
			var asked []string
			for len(f.asked) > 0 {
				asked = append(asked, <-f.asked)
			}
			if !slices.Equal(asked, c.asked) {
				t.Errorf("asked %q, not %q", asked, c.asked)
			}
			if kept := h.pid() == os.Getpid(); kept != c.kept {
				t.Errorf("kept: %v", kept)
			}
		})
	}
}

// Status replaces an idle previous install. With no daemon it starts none.
func TestStatusReplacesAnIdlePreviousInstall(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	old := h.fake(func(string) string {
		return `{"ok": true, "script": "/nonexistent/cast", "build": "0", "state": "idle"}` + "\n"
	})
	oldPID := h.pid()
	if oldPID == 0 {
		t.Fatal("the old fixture is not listening")
	}
	h.ok("nothing queued\n", "status")
	if pid := h.pid(); pid == 0 || pid == oldPID {
		t.Errorf("status left service PID %d, want a replacement for %d", pid, oldPID)
	}
	const quit = `{"cmd": "quit", "args": [], "opts": {}}`
	select {
	case got := <-old.asked:
		if got != quit {
			t.Errorf("old service was asked %s, want %s", got, quit)
		}
	default:
		t.Error("status did not ask the old service to quit")
	}
	select {
	case got := <-old.asked:
		t.Errorf("old service received an extra request %s", got)
	default:
	}
}

// TestGoingOnWithTheVideo: what the new service is asked when add replaces one that was playing.
func TestGoingOnWithTheVideo(t *testing.T) {
	t.Parallel()
	for hello, want := range map[string]string{
		`"host": "192.0.2.9", "tv": "attic", "via": "dlna"`:         `{"host": "192.0.2.9", "tv": "attic"}`,
		`"host": "192.0.2.9", "tv": "attic", "via": "chromecast"`:   `{"host": "192.0.2.9", "tv": "attic", "via": "chromecast"}`,
		`"host": "192.0.2.8", "tv": "kitchen"`:                      `{"host": "192.0.2.8", "tv": "kitchen", "via": "chromecast"}`, // as its line says
		`"host": "192.0.2.8", "tv": "kitchen", "via": "telepathy"`:  `{"host": "192.0.2.8", "tv": "kitchen", "via": "chromecast"}`,
		`"host": null, "tv": null`:                                  `{}`,
		`"host": null, "tv": "kitchen", "via": "chromecast"`:        `{"tv": "kitchen"}`,
		`"host": "192.0.2.9", "tv": "", "via": "dlna", "new": true`: `{"host": "192.0.2.9"}`,
	} {
		h := newHome(t)
		h.fake(func(cmd string) string {
			if cmd == "status" {
				return takeoverReply(takeoverState("playing"))
			}
			return `{"ok": true, "script": "/nonexistent/cast", "build": "0", "state": "playing", ` + hello + "}\n"
		})
		var said bytes.Buffer
		c := h.client(&said)
		var new *fake
		c.start = func(*os.File) *exec.Cmd {
			new = h.fake(func(cmd string) string {
				if cmd == "hello" {
					return takeoverHello(c)
				}
				return takeoverReply(takeoverState("playing"))
			})
			return exec.Command("true")
		}
		cmd := &command{stderr: io.Discard}
		via := func(tv string) string {
			if tv == "kitchen" {
				return "chromecast"
			}
			return cmd.via(tv)
		}
		if _, err := c.send("add", []any{"/v/b.mp4"}, py.NewObject().Set("host", "192.0.2.7"), via); err != nil {
			t.Fatal(err)
		}
		var token string
		for i, expected := range []struct{ cmd, args, opts string }{
			{resumeForAdd, "[]", want},
			{addAfterResume, `["/v/b.mp4"]`, `{"host": "192.0.2.7"}`},
		} {
			var data string
			select {
			case data = <-new.asked:
			default:
				t.Fatalf("%s: no %s request", hello, expected.cmd)
			}
			v, err := py.LoadText([]byte(data))
			if err != nil {
				t.Fatal(err)
			}
			req := py.AsObject(v)
			opts := py.AsObject(req.Get("opts"))
			if i == 0 {
				token = text(opts.Get("takeover"))
			}
			if token == "" || opts.Get("takeover") != token || opts.Get("instance") != "replacement-fixture" || opts.Get("queue_key") != queueKey(takeoverState("playing")) {
				t.Errorf("missing or wrong recovery guard: %v", opts)
			}
			plain := py.NewObject()
			for _, k := range opts.Keys {
				if k != "takeover" && k != "instance" && k != "queue_key" {
					plain.Set(k, opts.Get(k))
				}
			}
			if req.Get("cmd") != expected.cmd || py.Dumps(req.Get("args"), true) != expected.args || py.Dumps(plain, true) != expected.opts {
				t.Errorf("%s: got %s, %s, %s; want %v", hello, req.Get("cmd"), py.Dumps(req.Get("args"), true), py.Dumps(plain, true), expected)
			}
		}
		if want := "cast: restarting the background service (" + gone + ")\n"; said.String() != want {
			t.Errorf("%q", said.String())
		}
	}
}

// TestOnlyAddGoesOn: a new video, or an add to one that wasn't playing, is all the new service is
// asked. So is one from an install elsewhere, though it's the same build.
func TestOnlyAddGoesOn(t *testing.T) {
	t.Parallel()
	for _, was := range []struct{ cmd, state string }{{"play", "playing"}, {"add", "stopped"}, {"add", "idle"}} {
		h := newHome(t)
		var c *client
		h.fake(func(string) string {
			return py.Dumps(py.NewObject().Set("ok", true).Set("script", "/nonexistent/cast").Set("build", c.self.Build).
				Set("state", was.state).Set("host", "192.0.2.9"), true) + "\n"
		})
		c = h.client(io.Discard)
		var new *fake
		c.start = func(*os.File) *exec.Cmd {
			new = h.fake(func(string) string {
				return py.Dumps(py.NewObject().Set("ok", true).Set("build", c.self.Build).Set("script", c.self.Script), true) + "\n"
			})
			return exec.Command("true")
		}
		if _, err := c.send(was.cmd, []any{"/v/b.mp4"}, nil, nil); err != nil || new == nil {
			t.Fatal(was, err, "it stayed:", new == nil)
		}
		if got := <-new.asked; got != `{"cmd": "`+was.cmd+`", "args": ["/v/b.mp4"], "opts": {}}` {
			t.Error(was, got)
		}
	}
}

// TestStopAServiceThatsEnding: a service of another install (an upgrade) that is ending by
// itself hangs up without a word, and has let go of its lock by the time it's looked at. It
// isn't playing, and nothing was stopped: stop says nothing is playing (#383).
func TestStopAServiceThatsEnding(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.fake(func(string) string { return "" })
	answer, err := h.client(io.Discard).send("stop", nil, nil, nil)
	if err != nil || answer != nil {
		t.Errorf("stop: %v, %v; want no answer, as from no service", answer, err)
	}
}

func (h *home) client(stderr io.Writer) *client {
	c := newClient(h.run, h.state, stderr)
	c.helloWait, c.stopWait, c.startWait = 300*time.Millisecond, 300*time.Millisecond, 2*time.Second
	return c
}

// deaf listens on the socket and answers nothing, in a process of its own.
func (h *home) deaf(stubborn bool) *exec.Cmd {
	h.Helper()
	cmd := h.command("deaf", strconv.FormatBool(stubborn))
	cmd.Env = append(h.env, "CASTER_TEST_CAST=deaf")
	out, _ := cmd.StdoutPipe()
	if err := os.MkdirAll(h.run, 0o700); err != nil {
		h.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		h.Fatal(err)
	}
	h.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	if n, _ := out.Read(make([]byte, 1)); n != 1 {
		h.Fatal("it didn't start")
	}
	return cmd
}

func TestOneThatNeverAnswers(t *testing.T) {
	t.Parallel()
	for stubborn, want := range map[bool]syscall.Signal{false: syscall.SIGTERM, true: syscall.SIGKILL} {
		h := newHome(t)
		old := h.deaf(stubborn)
		c := h.client(io.Discard)
		c.start = func(*os.File) *exec.Cmd { return h.command("daemon") }
		ended := make(chan syscall.WaitStatus, 1)
		go func() { old.Wait(); ended <- old.ProcessState.Sys().(syscall.WaitStatus) }()
		if _, err := c.send("resync", nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		if s := <-ended; s.Signal() != want {
			t.Errorf("stubborn %v: it ended by %v, not %v", stubborn, s.Signal(), want)
		}
		if h.pid() == old.Process.Pid || h.pid() == 0 {
			t.Error("there's no new one")
		}
	}
}

// TestStopLeavesAnothersAlone: the service a client found has ended, and another client has put
// a new one in its place.
func TestStopLeavesAnothersAlone(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("", "resync")
	pid := h.pid()
	ended := exec.Command("true")
	if err := ended.Run(); err != nil {
		t.Fatal(err)
	}
	c := h.client(io.Discard)
	proc, _ := os.FindProcess(ended.Process.Pid)
	c.stop(&other{pid: ended.Process.Pid, proc: proc})
	if h.pid() != pid {
		t.Error("the new one was stopped")
	}
}

func TestAServiceThatDoesntStart(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	c := h.client(io.Discard)
	c.startWait = 20 * time.Second
	for _, cmd := range []*exec.Cmd{exec.Command("false"), exec.Command(h.path("nothing here"))} {
		c.start = func(*os.File) *exec.Cmd { return cmd }
		start := time.Now()
		_, err := c.send("resync", nil, nil, nil)
		if err == nil || err.Error() != "the background service didn't start; see "+filepath.Join(h.state, "daemon.log") {
			t.Error(err)
		}
		if time.Since(start) > 5*time.Second {
			t.Error("it waited for one that had ended")
		}
	}
	// Its settings are wrong
	h.env = append(h.env, "DLNA_PORT=eight")
	h.ok("cast: the background service didn't start; see "+filepath.Join(h.state, "daemon.log")+"\nexit 1", "resync")
	if log := h.log(); !strings.Contains(log, "cast: DLNA_PORT isn't a number: 'eight'\n") {
		t.Error(log)
	}
}

// TestThePortIsForCastingOnly: the service starts when something else has the port.
func TestThePortIsForCastingOnly(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	i := slices.IndexFunc(h.env, func(e string) bool { return strings.HasPrefix(e, "DLNA_PORT=") })
	// A port this test holds while the service starts.
	l, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	h.env[i] = "DLNA_PORT=" + strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	h.ok("", "resync")
	if h.pid() == 0 {
		t.Error(h.log())
	}
	// And that program, here this test, isn't taken for a service
	h.ok("", "quit")
	h.until("the service to end", func() bool { return h.pid() == 0 })
	h.ok("nothing is playing\n", "stop")
}

// TestTheDefaultPort: with no DLNA_PORT, the port is 8765, the service's as the client's. The
// service starts while another program has it on every address (it needs the port only to cast),
// that program isn't taken for a service, and a cast program that has it is told of.
// Not parallel: no other test here has this fixed port.
func TestTheDefaultPort(t *testing.T) {
	held, err := net.Listen("tcp4", "0.0.0.0:8765")
	if err != nil { // a caster of the developer's own, outside a sealed run
		if os.Getenv("BEAM_CONTRACT_STRICT") != "" {
			t.Fatalf("port 8765 isn't free (BEAM_CONTRACT_STRICT is set): %v", err)
		}
		t.Skip("port 8765 isn't free here:", err)
	}
	defer held.Close()
	h := newHome(t)
	h.env = slices.DeleteFunc(h.env, func(e string) bool { return strings.HasPrefix(e, "DLNA_PORT=") })
	h.ok("", "resync")
	if h.pid() == 0 || !strings.Contains(h.log(), "cast daemon on :8765, control ") {
		t.Fatal(h.log())
	}
	h.ok("", "quit")
	h.until("the service to end", func() bool { return h.pid() == 0 })
	h.ok("nothing is playing\n", "stop")
	held.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.exe)
	// The client's default, from a program that was told the same port
	cmd.Args, cmd.Env = []string{"cast", "daemon"}, append(slices.Clone(h.env), "CASTER_TEST_CAST=elsewhere", "DLNA_PORT=8765")
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	if n, _ := out.Read(make([]byte, 1)); n != 1 {
		t.Fatal("it didn't start")
	}
	h.ok(fmt.Sprintf("cast: can't reach the background service that's running (process %d), so it goes on as it is\nexit 1", cmd.Process.Pid), "stop")
}

func TestProgramName(t *testing.T) {
	for line, want := range map[string]string{
		"/usr/bin/cast daemon": "cast", "python3 -B /home/x/.local/bin/cast daemon": "cast", "/usr/bin/python3.12 -I -c print(1)": "python3.12",
		"python3 -m http.server": "python3", "/bin/bash": "bash", "/opt/dlna cast 192.0.2.1 /v/secret.mp4": "dlna", "shred x": "shred", "": "",
		"/Library/Frameworks/Python.framework/Versions/3.13/Resources/Python.app/Contents/MacOS/Python -I /path/bin/cast daemon": "cast",
		"/usr/local/bin/Python /path/bin/cast daemon": "Python",
	} {
		var args []string
		if line != "" {
			args = strings.Split(line, " ")
		}
		if got := programName(args); got != want {
			t.Errorf("%q: %q", line, got)
		}
	}
}

func needIPv6Loopback(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp6", "[::1]:0")
	if unavailableListener(err) {
		t.Skip("IPv6 loopback is unavailable")
	}
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

func TestElsewherePortReservesBothFamilies(t *testing.T) {
	needIPv6Loopback(t)
	// Darwin can choose an IPv4-only socket for a generic wildcard bind.
	// Reproduce that choice on any platform with real sockets.
	listeners, err := reserveElsewherePort("0", func(network, address string) (net.Listener, error) {
		if network == "tcp" {
			network = "tcp4"
		}
		return listenElsewhere(network, address)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range listeners {
		defer l.Close()
	}
	port := strconv.Itoa(listeners[0].Addr().(*net.TCPAddr).Port)
	for _, at := range []struct{ network, host string }{{"tcp4", "127.0.0.1"}, {"tcp6", "::1"}} {
		other, err := net.Listen(at.network, net.JoinHostPort(at.host, port))
		if err == nil {
			other.Close()
			t.Errorf("a competing %s listener took the reserved numeric port", at.network)
		} else if !errors.Is(err, syscall.EADDRINUSE) {
			t.Errorf("checking %s reservation: %v", at.network, err)
		}
	}
}

func TestElsewherePortRetriesEphemeralFamilyConflict(t *testing.T) {
	needIPv6Loopback(t)
	var first net.Listener
	var ipv6Attempts int
	listeners, err := reserveElsewherePort("0", func(network, address string) (net.Listener, error) {
		if network == "tcp6" {
			ipv6Attempts++
			if ipv6Attempts == 1 {
				return nil, syscall.EADDRINUSE
			}
		}
		l, err := listenElsewhere(network, address)
		if first == nil && err == nil {
			first = l
		}
		return l, err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range listeners {
		defer l.Close()
	}
	if ipv6Attempts < 2 || len(listeners) != 2 {
		t.Fatalf("didn't retry the second family: %d IPv6 attempts, %d listeners", ipv6Attempts, len(listeners))
	}
	if err := first.Close(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("first failed reservation wasn't released: %v", err)
	}
}

func TestElsewherePortSecondFamilyFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		keep bool
	}{
		{"unsupported IPv6", syscall.EAFNOSUPPORT, true},
		{"fixed port conflict", syscall.EADDRINUSE, false},
		{"unexpected failure", syscall.EACCES, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v4, err := listenElsewhere("tcp4", ":0")
			if err != nil {
				t.Fatal(err)
			}
			defer v4.Close()
			port := strconv.Itoa(v4.Addr().(*net.TCPAddr).Port)
			calls := 0
			listeners, err := reserveElsewherePort(port, func(network, address string) (net.Listener, error) {
				calls++
				if address != ":"+port || calls > 2 {
					t.Fatalf("fixed port changed or retried: %s, %s", network, address)
				}
				if network == "tcp4" {
					return v4, nil
				}
				return nil, tc.err
			})
			if tc.keep {
				if err != nil || len(listeners) != 1 || listeners[0] != v4 {
					t.Fatalf("IPv4 reservation should survive unavailable IPv6: %v", err)
				}
				if err := v4.Close(); err != nil {
					t.Fatalf("valid listener was closed: %v", err)
				}
			} else {
				if !errors.Is(err, tc.err) || len(listeners) != 0 || calls != 2 {
					t.Fatalf("fixed-port failure should be propagated: %v, calls=%d", err, calls)
				}
				if err := v4.Close(); !errors.Is(err, net.ErrClosed) {
					t.Fatalf("failed reservation wasn't released: %v", err)
				}
			}
		})
	}
}

// TestStopSaysWhatItCantReach: a service that plays, with its socket in another runtime folder.
func TestStopSaysWhatItCantReach(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	// The child runs for a minute, and what reads its output reads until it says something or
	// ends: a deadline ends it, so a test that fails says so in seconds, not in a minute.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, h.exe)
	cmd.Args, cmd.Env = []string{"cast", "daemon"}, append(slices.Clone(h.env), "CASTER_TEST_CAST=elsewhere")
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	// The child binds :0 and reports the port while its listeners are still open.
	line, err := bufio.NewReader(out).ReadString('\n')
	port, parseErr := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || parseErr != nil || port <= 0 {
		t.Fatalf("it didn't start: %q (%v, %v)", line, err, parseErr)
	}
	// A different host or address family can share a port picked on just
	// one loopback address. Keep any competing listener open for the stop
	// probe: the fixture must identify the child unambiguously.
	for _, at := range []struct{ network, host string }{{"tcp4", "127.0.0.2"}, {"tcp6", "::1"}} {
		available, err := net.Listen(at.network, net.JoinHostPort(at.host, "0"))
		if unavailableListener(err) {
			continue // this loopback address/family is unavailable here
		}
		if err != nil {
			t.Fatal(err)
		}
		available.Close()
		other, err := net.Listen(at.network, net.JoinHostPort(at.host, strconv.Itoa(port)))
		if err == nil {
			t.Errorf("another listener could take the child's numeric port on %s", at.host)
			defer other.Close()
		} else if !errors.Is(err, syscall.EADDRINUSE) {
			t.Errorf("checking the child's port on %s: %v", at.host, err)
		}
	}
	h.env = append(h.env, "DLNA_PORT="+strconv.Itoa(port))
	h.ok(fmt.Sprintf("cast: can't reach the background service that's running (process %d), so it goes on as it is\nexit 1", cmd.Process.Pid), "stop")
}

// TestStopStartsNothing: with no service there's nothing to stop.
func TestStopStartsNothing(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.install()
	none := func(after string) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		if h.pid() != 0 {
			t.Error("there's a service after " + after)
		}
	}
	h.ok("nothing is playing\n", "stop")
	none("stop")
	h.ok("", "play", h.path("a.mp4"))
	h.ok("", "stop")
	if h.pid() == 0 {
		t.Error("the service has gone")
	}
	h.ok("", "stop") // again, with a service there: as ever

	// One of another install that has nothing to do ends, and no other takes its place
	h.upgrade()
	h.ok("nothing is playing\n", "stop")
	none("an upgrade and stop")
}
