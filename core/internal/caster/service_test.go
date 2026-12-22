package caster

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// The service and its client are tried as the programs they are: this test binary is cast when
// CASTER_TEST_CAST is set, with a player that has no TV.

func TestMain(m *testing.M) {
	if os.Getenv("CASTER_TEST_CAST") != "" {
		if os.Getenv("XDG_RUNTIME_DIR") == "" { // it'd be the real one's, in /tmp
			fmt.Println("no XDG_RUNTIME_DIR")
			os.Exit(3)
		}
		if os.Getenv("CASTER_TEST_CAST") == "deaf" { // a service that hears nothing (client_test.go)
			if os.Args[2] == "true" {
				signal.Ignore(syscall.SIGTERM)
			}
			if _, err := net.Listen("unix", filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "cast", "control.sock")); err != nil {
				os.Exit(3)
			}
			fmt.Print("x")
			time.Sleep(time.Minute)
			os.Exit(0)
		}
		if os.Getenv("CASTER_TEST_CAST") == "elsewhere" { // one that serves a TV, at a socket this test's clients don't know of (client_test.go)
			// Stop identifies a caster by the numeric port across all addresses.
			// Hold a wildcard listener for each supported address family so
			// another test cannot own the same port.
			listeners, err := reserveElsewherePort(os.Getenv("DLNA_PORT"), listenElsewhere)
			if err != nil {
				os.Exit(3)
			}
			fmt.Println(listeners[0].Addr().(*net.TCPAddr).Port)
			time.Sleep(time.Minute)
			for _, l := range listeners {
				l.Close()
			}
			os.Exit(0)
		}
		if ms, _ := strconv.Atoi(os.Getenv("CASTER_TEST_LATE")); ms > 0 && len(os.Args) > 1 && os.Args[1] == "daemon" {
			time.Sleep(time.Duration(ms) * time.Millisecond) // a service slow to start, as on a busy machine
		}
		os.Exit(Main(os.Args[1:], nil, func(s *Service, _ string) player {
			if ms, _ := strconv.Atoi(os.Getenv("CASTER_TEST_IDLE")); ms > 0 {
				s.idleEnd = time.Duration(ms) * time.Millisecond
			}
			if ms, _ := strconv.Atoi(os.Getenv("CASTER_TEST_ALONE")); ms > 0 {
				s.aloneEnd = time.Duration(ms) * time.Millisecond
			}
			s.tick, s.lookEvery = 50*time.Millisecond, 100*time.Millisecond
			return &pretend{state: "idle", via: "dlna", index: -1}
		}))
	}
	if os.Getenv("BEAM_TEST_PROXIED") == "" { // TestAProxyFromTheEnvironment's, which has one
		proxyOf = func(*http.Request) (*url.URL, error) { return nil, nil } // not the developer's
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(offTheNetwork(m.Run))
}

func listenElsewhere(network, address string) (net.Listener, error) {
	// macOS can permit a second specific-address bind with SO_REUSEADDR.
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var optionErr error
		if err := c.Control(func(fd uintptr) {
			optionErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 0)
		}); err != nil {
			return err
		}
		return optionErr
	}}
	return lc.Listen(context.Background(), network, address)
}

func unavailableListener(err error) bool {
	return errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EPROTONOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL)
}

func reserveElsewherePort(port string, listen func(network, address string) (net.Listener, error)) ([]net.Listener, error) {
	// A generic tcp wildcard need not reserve both families. Pick the port
	// on IPv4, then hold the same numeric port on an explicit IPv6-only
	// listener. Leave IPv4 open throughout, including the second bind.
	for range 10 {
		v4, err := listen("tcp4", net.JoinHostPort("", port))
		if err != nil {
			return nil, err
		}
		chosen := strconv.Itoa(v4.Addr().(*net.TCPAddr).Port)
		v6, err := listen("tcp6", net.JoinHostPort("", chosen))
		if err == nil {
			return []net.Listener{v4, v6}, nil
		}
		if unavailableListener(err) {
			return []net.Listener{v4}, nil
		}
		v4.Close()
		if (port != "0" && port != "") || !errors.Is(err, syscall.EADDRINUSE) {
			return nil, err
		}
		// An ephemeral IPv4 port can already belong to another IPv6
		// listener. Pick a fresh ephemeral port and try both again.
	}
	return nil, errors.New("couldn't reserve a port on both address families")
}

// pretend is a player whose videos play at once, at 3:20 of 10:00.
type pretend struct {
	state, host, tv, via string
	srcs                 []string
	index                int
}

func (p *pretend) Poll() {}
func (p *pretend) End() {
	ms, _ := strconv.Atoi(os.Getenv("CASTER_TEST_END")) // how long it takes to
	time.Sleep(time.Duration(ms) * time.Millisecond)
	fmt.Fprintln(os.Stderr, "the player ended")
}

func (p *pretend) Status() status {
	o := py.NewObject().Set("state", p.state).Set("message", "").Set("index", p.index)
	title, src, kind, at, length := "", "", "", 0, 0
	if p.index >= 0 {
		title, src, kind = filepath.Base(p.srcs[p.index]), p.srcs[p.index], "file"
	}
	if p.state != "idle" {
		at, length = 200, 600
	}
	queue := []any{}
	for _, s := range p.srcs {
		queue = append(queue, py.NewObject().Set("title", filepath.Base(s)).Set("src", s).Set("kind", "file").Set("duration", 0))
	}
	o.Set("title", title).Set("src", src).Set("kind", kind).Set("position", at).Set("duration", length).Set("mode", "").
		Set("subtitles", false).Set("resumed_from", 0).Set("via", p.via).Set("queue", queue)
	return status{State: o, Host: p.host, TV: p.tv, Via: p.via}
}

func (p *pretend) Do(cmd string, args []any, opts *py.Object) error {
	start := func(i int) {
		p.index, p.state = i, "playing"
		if h := text(opts.Get("host")); h != "" {
			p.host, p.tv, p.via = h, text(opts.Get("tv")), "dlna"
			if opts.Has("via") {
				p.via = text(opts.Get("via"))
			}
		}
	}
	switch cmd {
	case "play", "add":
		if cmd == "play" {
			p.srcs, p.index = nil, -1
		}
		first := len(p.srcs)
		for _, a := range args {
			p.srcs = append(p.srcs, a.(string))
		}
		if cmd == "play" || !active(p.state) {
			start(first)
		}
	case "pause":
		p.state = "paused"
	case "resume":
		if len(p.srcs) > 0 {
			start(max(0, p.index))
		}
	case "stop":
		if p.state = "stopped"; len(p.srcs) == 0 {
			p.state = "idle"
		}
	case "next", "resync": // nothing there
	case "jump":
		return errors.New("the TV said no to " + text(args[0]))
	case "restart":
		panic("oh no")
	case "seek":
		fmt.Fprintln(os.Stderr, "the player is busy")
		time.Sleep(5 * time.Second)
	default:
		return refusal("unknown command " + py.Repr(cmd))
	}
	return nil
}

// home is a scratch home, with one TV in it and a `beam` that says its address.
type home struct {
	*testing.T
	dir, run, state, exe string
	env                  []string
}

func newHome(t *testing.T) *home {
	t.Helper()
	// Short: a socket's path has room for 104 bytes on macOS
	dir, err := os.MkdirTemp("", "cs")
	if err != nil {
		t.Fatal(err)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &home{T: t, dir: dir, run: filepath.Join(dir, "r", "cast"), state: filepath.Join(dir, "state", "cast"), exe: exe}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Cleanup(h.end)
	for _, d := range []string{"r", "bin", "config/beam"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.write("bin/beam", "#!/bin/sh\n[ \"$*\" = 'tv host' ] && echo 192.0.2.7\n", 0o755)
	h.write("config/beam/config.toml", "tv.living.kind = \"dlna\"\ntv.living.host = \"192.0.2.7\"\ntv.kitchen.kind = \"chromecast\"\ntv.kitchen.host = \"192.0.2.8\"\n", 0o600)
	h.write("a.mp4", "x", 0o600)
	h.write("b.mp4", "x", 0o600)
	h.env = []string{"CASTER_TEST_CAST=1", "HOME=" + dir, "XDG_RUNTIME_DIR=" + filepath.Join(dir, "r"), "XDG_STATE_HOME=" + filepath.Join(dir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(dir, "config"), "XDG_CACHE_HOME=" + filepath.Join(dir, "cache"), "BEAM_NO_DISCOVERY=1", "LANG=C.UTF-8",
		"DLNA_PORT=0", "PATH=" + filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"), "TMPDIR=" + dir}
	return h
}

func (h *home) path(name string) string { return filepath.Join(h.dir, name) }

func (h *home) write(name, text string, mode os.FileMode) {
	h.Helper()
	if err := os.WriteFile(h.path(name), []byte(text), mode); err != nil {
		h.Fatal(err)
	}
}

func (h *home) command(args ...string) *exec.Cmd {
	cmd := exec.Command(h.exe, args...)
	cmd.Env = h.env
	return cmd
}

// says runs a command, and gives its output, its errors in it, and its exit code.
func (h *home) says(cmd *exec.Cmd) string {
	h.Helper()
	out, err := cmd.CombinedOutput()
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
		return fmt.Sprintf("%sexit %d", out, ee.ExitCode())
	} else if err != nil { // not Fatal: the goroutine may not be the test's
		h.Error(err)
		return err.Error()
	}
	return string(out)
}

func (h *home) cast(args ...string) string { h.Helper(); return h.says(h.command(args...)) }

func (h *home) ok(want string, args ...string) {
	h.Helper()
	if got := h.cast(args...); got != want {
		h.Fatalf("cast %q said %q, not %q\ndaemon.log:\n%s", args, got, want, h.log())
	}
}

func (h *home) log() string {
	data, _ := os.ReadFile(filepath.Join(h.state, "daemon.log"))
	return string(data)
}

func (h *home) connect() *net.UnixConn {
	c, err := net.Dial("unix", filepath.Join(h.run, "control.sock"))
	if err != nil {
		return nil
	}
	c.SetDeadline(time.Now().Add(30 * time.Second))
	return c.(*net.UnixConn)
}

// pid is the service's: the one at the socket, which this test's commands started.
func (h *home) pid() int {
	c := h.connect()
	if c == nil {
		return 0
	}
	defer c.Close()
	return peerPID(c)
}

// tell sends the service a line, and gives its answer.
func (h *home) tell(line string) map[string]any {
	h.Helper()
	c := h.connect()
	if c == nil {
		h.Fatal("there's no service")
	}
	defer c.Close()
	io.WriteString(c, line+"\n")
	answer, _ := bufio.NewReader(c).ReadBytes('\n')
	var o map[string]any
	if err := json.Unmarshal(answer, &o); err != nil {
		h.Fatalf("%s: %q: %v", line, answer, err)
	}
	return o
}

func (h *home) end() {
	if pid := h.pid(); pid > 0 && pid != os.Getpid() {
		syscall.Kill(pid, syscall.SIGKILL)
		h.until("the service to end", func() bool { return h.pid() == 0 })
	}
}

func (h *home) until(what string, so func() bool) {
	h.Helper()
	for end := time.Now().Add(20 * time.Second); !so(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			h.Fatalf("waited 20 s for %s\ndaemon.log:\n%s", what, h.log())
		}
	}
}

func TestTheFirstCommandStartsTheServiceAndTheRestUseIt(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("nothing queued\n", "status")
	h.ok("", "quit")
	if h.pid() != 0 {
		t.Fatal("status or quit started a service")
	}
	if err := os.MkdirAll(h.state, 0o700); err != nil {
		t.Fatal(err)
	}
	h.write("state/cast/daemon.log", "from before\n", 0o644)
	h.ok("", "resync")
	pid := h.pid()
	h.ok("", "resync")
	if pid == 0 || h.pid() != pid {
		t.Error("the second command had another service")
	}
	for path, mode := range map[string]os.FileMode{h.run: 0o700, filepath.Join(h.run, "control.sock"): 0o600, filepath.Join(h.state, "daemon.log"): 0o600} {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", path, st.Mode(), err)
		}
	}
	if log := h.log(); !strings.HasPrefix(log, "from before\n") || strings.Count(log, " cast daemon on :") != 1 {
		t.Error(log)
	}
	h.ok("", "play", h.path("a.mp4"), h.path("b.mp4"))
	h.ok("playing  3:20 / 10:00\n▶  1. a.mp4\n   2. b.mp4\n", "status")
	h.ok("", "quit")
	h.until("the service to end", func() bool { return syscall.Kill(pid, 0) != nil })
	if !strings.Contains(h.log(), "the player ended") {
		t.Error("the player wasn't told")
	}
}

func TestSeveralClientsAtOnceStartOneService(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	said := make(chan string)
	for range 8 {
		go func() { said <- h.cast("resync") }()
	}
	for range 8 {
		if s := <-said; s != "" {
			t.Error(s)
		}
	}
	if n := strings.Count(h.log(), "cast daemon on :"); n != 1 {
		t.Errorf("%d services\n%s", n, h.log())
	}
	// Nor is another left waiting for this one's end: once it's gone, none comes
	pid := h.pid()
	h.ok("", "quit")
	h.until("it to end", func() bool { return syscall.Kill(pid, 0) != nil })
	time.Sleep(500 * time.Millisecond)
	if h.pid() != 0 || strings.Count(h.log(), "cast daemon on :") != 1 {
		t.Errorf("another service took over after quit\n%s", h.log())
	}
}

// A command whose service was slow to start, while another's answered, leaves none behind: it
// would take over once that one had gone.
func TestAServiceStartedTooLateIsntLeft(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	late := h.command("resync")
	late.Env = append(slices.Clip(h.env), "CASTER_TEST_LATE=1500")
	said := make(chan string)
	go func() { said <- h.says(late) }()
	time.Sleep(300 * time.Millisecond) // its service is asleep: this one's starts first
	h.ok("", "resync")
	if s := <-said; s != "" {
		t.Error(s)
	}
	h.ok("", "quit")
	time.Sleep(2500 * time.Millisecond) // the late one's would have woken by now
	if h.pid() != 0 || strings.Count(h.log(), "cast daemon on :") != 1 {
		t.Errorf("the late service took over after quit\n%s", h.log())
	}
}

func TestAServiceThatDied(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("", "resync")
	pid := h.pid()
	syscall.Kill(pid, syscall.SIGKILL)
	h.until("it to end", func() bool { return h.pid() == 0 })
	if _, err := os.Stat(filepath.Join(h.run, "control.sock")); err != nil {
		t.Fatal("its socket went too")
	}
	h.ok("nothing queued\n", "status")
	h.ok("", "resync")
	if h.pid() == 0 {
		t.Error("no new one")
	}
}

func TestSignalsAreAQuit(t *testing.T) {
	t.Parallel()
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		h := newHome(t)
		h.ok("", "resync")
		pid := h.pid()
		syscall.Kill(pid, s)
		h.until("it to end", func() bool { return syscall.Kill(pid, 0) != nil })
		if !strings.Contains(h.log(), "the player ended") {
			t.Error(s, ": the player wasn't told")
		}
	}
}

func TestItEndsByItself(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.env = append(h.env, "CASTER_TEST_IDLE=400")
	h.ok("", "resync")
	h.until("its idle end", func() bool { return h.pid() == 0 })
	if !strings.Contains(h.log(), "idle for an hour; exiting") {
		t.Error(h.log())
	}

	// Not while it plays, nor while there's a watcher
	h.ok("", "play", h.path("a.mp4"))
	time.Sleep(700 * time.Millisecond)
	if h.pid() == 0 {
		t.Fatal("it ended while it played")
	}
	c := h.connect()
	defer c.Close()
	io.WriteString(c, `{"cmd": "watch"}`+"\n")
	h.ok("", "stop")
	time.Sleep(700 * time.Millisecond)
	if h.pid() == 0 {
		t.Fatal("it ended under a watcher")
	}
	c.Close()
	h.until("its idle end", func() bool { return h.pid() == 0 })

	// Its socket was taken away (a cleaned-up runtime folder): nobody can reach it again
	h.env = h.env[:len(h.env)-1]
	h.ok("", "resync")
	pid := h.pid()
	if err := os.Remove(filepath.Join(h.run, "control.sock")); err != nil {
		t.Fatal(err)
	}
	h.until("it to notice", func() bool { return syscall.Kill(pid, 0) != nil })
}

// TestOneNobodyWaitsFor: it was slow to start, and the service it lost to has quit since.
func TestOneNobodyWaitsFor(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.env = append(h.env, "CASTER_TEST_ALONE=400")
	if err := os.MkdirAll(h.run, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := h.command("daemon")
	var said bytes.Buffer
	cmd.Stderr = &said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	late := time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	if err := cmd.Wait(); err != nil || !late.Stop() || !strings.Contains(said.String(), "no client came; exiting") {
		t.Errorf("%v: %s", err, said.String())
	}
	// One that a client has reached stays
	h.ok("", "resync")
	time.Sleep(900 * time.Millisecond)
	if h.pid() == 0 {
		t.Error(h.log())
	}
}

// TestItHoldsNothingOfItsClients: neither its terminal nor its folder.
func TestItHoldsNothingOfItsClients(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("", "resync")
	pid := h.pid()
	if group, err := syscall.Getpgid(pid); err != nil || group != pid {
		t.Error("it's in its client's process group:", group, err)
	}
	if dir, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err == nil && dir != "/" { // Linux's only
		t.Error("its folder is", dir)
	}
}

// TestANewerOnesSocketStays: a service that ends leaves the socket to the one that has it now.
func TestANewerOnesSocketStays(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("", "resync")
	old := h.pid()
	if err := os.Remove(socketIn(h.run)); err != nil {
		t.Fatal(err)
	}
	h.fake(func(string) string { return "{}\n" })
	h.until("the old one to end", func() bool { return syscall.Kill(old, 0) != nil })
	if h.pid() != os.Getpid() {
		t.Error("the newer one's socket is gone")
	}
}

// TestClaim: it waits for a service that's ending, and says at once what else is wrong.
func TestClaim(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := newService(dir, 0, &serviceLog{w: io.Discard})
	unlock, err := s.claim(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.claim(0); err != errSilent {
		t.Error("a second one:", err)
	}
	time.AfterFunc(200*time.Millisecond, unlock)
	if unlock, err = s.claim(20 * time.Second); err != nil {
		t.Fatal("once the first has ended:", err)
	}
	unlock()
	s.dir = filepath.Join(dir, "nothing here")
	if _, err := s.claim(0); !errors.Is(err, os.ErrNotExist) {
		t.Error("with no folder:", err)
	}
}

func TestAnErrorsOtherTextInBeamsLog(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var own bytes.Buffer
	(&serviceLog{w: &own}).failed("play", fmt.Errorf("it: %w", &Error{"can't play Secret Film", "can't play a file"}))
	data, _ := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "beam", "beam.log"))
	if !strings.Contains(string(data), "play: can't play a file") || strings.Contains(string(data), "Secret") {
		t.Errorf("%q", data)
	}
	if !strings.Contains(own.String(), "play: it: can't play Secret Film") {
		t.Errorf("%q", own.String())
	}
}

func TestBuild(t *testing.T) {
	p, when := filepath.Join(t.TempDir(), "x"), time.Unix(1, 0)
	seen := map[string]bool{buildOf(p): true}
	for _, text := range []string{"a", "ab"} { // of the same time
		if err := errors.Join(os.WriteFile(p, []byte(text), 0o600), os.Chtimes(p, when, when)); err != nil {
			t.Fatal(err)
		}
		seen[buildOf(p)] = true
	}
	if len(seen) != 3 {
		t.Error(seen)
	}
}

func TestTheSocket(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("", "resync")
	// What a client says, and what both services answered but for who they are
	lines := []string{"not json", `{"args": []}`, `{"cmd": "hello"}`, `{"cmd": "status"}`, `{"cmd": "dance"}`, `{"cmd": "it's"}`,
		`{"cmd": "dance", "args": [1], "opts": {"new": true}, "since": "2030"}`, `{"cmd": "status", "since": 2030}`,
		`{"cmd": "play", "args": ["/v/a.mp4"], "opts": {"host": "192.0.2.7", "tv": "living", "new": [1]}}`, `{"cmd": "hello", "new": 1}`,
		`{"cmd": "play", "args": ["/v/\udcff \ud83d\ude00.mp4"], "opts": {"host": "192.0.2.8", "tv": "kitchen", "via": "chromecast"}}`,
		`{"cmd": "stop"}`, `{"cmd": "hello"}`}
	answers := func(h *home) (out []map[string]any) {
		for _, l := range lines {
			c := h.connect()
			io.WriteString(c, l+"\n")
			line, _ := bufio.NewReader(c).ReadBytes('\n')
			c.Close()
			var o map[string]any
			v, err := py.LoadText(line) // a name's odd byte survives it
			if err == nil {
				err = json.Unmarshal([]byte(strings.ReplaceAll(py.Dumps(v, true), `\udc`, `_dc`)), &o)
			}
			if err != nil {
				h.Errorf("%s: %q %v", l, line, err)
			}
			if who, ok := o["script"]; ok {
				if pid, _ := o["pid"].(float64); int(pid) != h.pid() || who == "" || len(o["build"].(string)) != 16 {
					h.Errorf("%s: %v", l, o)
				}
				delete(o, "script")
				delete(o, "pid")
				delete(o, "build")
				if instance, _ := o["instance"].(string); instance == "" {
					t.Errorf("%s: missing instance: %v", l, o)
				}
				delete(o, "instance") // the Python socket fixture did not have this field
			}
			out = append(out, o)
		}
		return out
	}
	got := answers(h)
	if got[4]["error"] != "unknown command 'dance'" || got[4]["state"].(map[string]any)["state"] != "idle" {
		t.Error(got[4])
	}
	if got[0]["error"] != "bad request" || got[9]["tv"] != "living" || got[2]["tv"] != nil {
		t.Error(got[0], got[9], got[2])
	}
	// Only Go's: cast hung up on these without a word
	for line, want := range map[string]string{`[1]`: "bad request", `{"cmd": "play", "args": 5}`: "bad request", `{"cmd": 5}`: "unknown command 5"} {
		if o := h.tell(line); o["error"] != want {
			t.Errorf("%s: %v", line, o)
		}
	}
	// A client that says nothing, and one that stops halfway, hold nobody up
	one, two := h.connect(), h.connect()
	defer one.Close()
	defer two.Close()
	io.WriteString(two, `{"cmd": "sta`)
	h.tell(`{"cmd": "stop"}`)

	// The Python service's, taken from it while it was here
	var theirs []map[string]any
	if data, err := os.ReadFile("testdata/python-socket.json"); err != nil || json.Unmarshal(data, &theirs) != nil || len(theirs) != len(lines) {
		t.Fatal("testdata/python-socket.json:", err)
	}
	for i, want := range theirs {
		if !reflect.DeepEqual(got[i], want) {
			t.Errorf("%s:\nGo     %v\nPython %v", lines[i], got[i], want)
		}
	}
}

func TestABusyPlayer(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("", "play", h.path("a.mp4"))
	busy := make(chan string)
	go func() { busy <- h.cast("seek", "5") }() // takes it five seconds
	h.until("the player to be at it", func() bool { return strings.Contains(h.log(), "the player is busy") })
	if o := h.tell(`{"cmd": "hello"}`); o["state"] != "playing" {
		t.Error(o)
	}
	h.ok("playing  3:20 / 10:00\n▶  1. a.mp4\n", "status")
	select {
	case <-busy:
		t.Fatal("the answers waited for the player")
	default:
	}
	if s := <-busy; s != "" {
		t.Error(s)
	}
}

func TestWhatGoesWrongInThePlayer(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("", "play", h.path("a.mp4"))
	pid := h.pid()
	h.ok("cast: the TV said no to /v/secret.mp4\nexit 1", "jump", "/v/secret.mp4")
	h.ok("cast: something went wrong in Beam; see: beam logs\nexit 1", "restart")
	h.ok("", "pause")
	if h.pid() != pid {
		t.Error("the service ended")
	}
	h.tell(`{"cmd": "a secret"}`)
	if log := h.log(); !strings.Contains(log, "restart: crashed: oh no\n") || !strings.Contains(log, "pretend).Do") {
		t.Error(log)
	}
	data, err := os.ReadFile(h.path("state/beam/beam.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{" cast WARN ", "jump: the TV said no to ", "restart crashed: oh no", " cast ERROR "} {
		if !strings.Contains(string(data), want) {
			t.Errorf("no %q in beam's log:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "secret") {
		t.Errorf("a name is in beam's log:\n%s", data)
	}
}

func TestWatch(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	cmd := h.command("watch") // it starts the service
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewReader(out)
	state := func() string {
		line, err := lines.ReadBytes('\n')
		var o map[string]any
		if json.Unmarshal(line, &o) != nil {
			t.Fatalf("%q %v", line, err)
		}
		return o["state"].(string)
	}
	seen := []string{state()}
	h.ok("", "play", h.path("a.mp4"))
	h.ok("", "pause")
	h.ok("", "pause") // no change, no line
	h.ok("", "stop")
	seen = append(seen, state(), state(), state())
	if want := []string{"idle", "playing", "paused", "stopped"}; !slices.Equal(seen, want) {
		t.Error(seen)
	}
	h.ok("", "quit")
	if rest, _ := io.ReadAll(lines); len(rest) > 0 {
		t.Errorf("%q", rest)
	}
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
}

func TestWatchEndsWell(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	// Ctrl-C
	cmd := h.command("watch")
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(out).ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	cmd.Process.Signal(syscall.SIGINT)
	if err := cmd.Wait(); err != nil {
		t.Error("Ctrl-C:", err)
	}
	// Its reader goes away
	cmd = h.command("watch")
	out, _ = cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(out).ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	out.Close()
	h.ok("", "play", h.path("a.mp4"))
	if err := cmd.Wait(); err != nil {
		t.Error("no reader:", err)
	}
}

func TestAWatcherThatDoesntReadIsDropped(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	args := []string{"play"}
	for range 400 {
		args = append(args, h.path("a.mp4"))
	}
	h.ok("", args...)
	c := h.connect()
	defer c.Close()
	io.WriteString(c, `{"cmd": "watch"}`+"\n")
	r := bufio.NewReader(c)
	line, err := r.ReadBytes('\n')
	if err != nil || len(line) < 30_000 {
		t.Fatal(len(line), err)
	}
	for i := range 40 { // each a change: far more than its socket holds
		h.tell(`{"cmd": "` + []string{"pause", "resume"}[i%2] + `"}`)
	}
	if rest, err := io.ReadAll(r); err != nil || len(rest) >= 40*len(line) {
		t.Error(len(rest), len(line), err)
	}
	if s := h.cast("status"); !strings.HasPrefix(s, "playing") {
		t.Error(s)
	}
}
