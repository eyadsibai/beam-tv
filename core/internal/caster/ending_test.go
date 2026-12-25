package caster

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// The moments when a service is hard to reach: too busy to take a connection, ending, or with
// its socket gone.

// TestABusyServicesSocketIsLeftAlone: one with more clients than it has got round to isn't one
// that died. (macOS says ECONNREFUSED for both.)
func TestABusyServicesSocketIsLeftAlone(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Linux tells a busy socket from a dead one")
	}
	h := newHome(t)
	if err := os.MkdirAll(h.run, 0o700); err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := errors.Join(syscall.Bind(fd, &syscall.SockaddrUnix{Name: socketIn(h.run)}), syscall.Listen(fd, 1)); err != nil {
		t.Fatal(err)
	}
	for { // until it has no room for another
		c, err := net.Dial("unix", socketIn(h.run))
		if err != nil {
			break
		}
		defer c.Close()
	}
	was, err := os.Stat(socketIn(h.run))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newService(h.run, 0, &serviceLog{w: io.Discard}).claim(0); err != errAnother {
		t.Error("another service:", err)
	}
	c := h.client(io.Discard)
	if c.gone(&other{}, 200*time.Millisecond) {
		t.Error("a client takes it for gone")
	}
	if _, _, err := c.reach("pause", true); err == nil || !strings.Contains(err.Error(), "can't reach the background service") {
		t.Error("a client:", err)
	}
	if now, err := os.Stat(socketIn(h.run)); err != nil || !os.SameFile(was, now) {
		t.Error("its socket was taken from it")
	}
	// Once it gets round to them, the client that waited is let in
	c.helloWait = 20 * time.Second
	time.AfterFunc(200*time.Millisecond, func() {
		if in, _, err := syscall.Accept(fd); err == nil {
			syscall.Close(in)
		}
	})
	conn, err := c.open(false)
	if conn == nil {
		t.Fatal(err)
	}
	conn.Close()
}

// TestACommandForOneThatsEnding: it hung up without a word, so nothing was done, and the client
// says so.
func TestACommandForOneThatsEnding(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	c := h.client(io.Discard)
	h.fake(func(cmd string) string {
		if cmd == "hello" {
			return py.Dumps(py.NewObject().Set("script", c.self.Script).Set("build", c.self.Build).Set("state", "playing"), true) + "\n"
		}
		return ""
	})
	if _, err := c.send("play", []any{"a.mp4"}, nil, nil); err != errNoAnswer {
		t.Error(err)
	}
}

// within runs a service in this process, with this player.
func within(t *testing.T, p player, change func(*Service)) (s *Service, dir string, ended chan error) {
	t.Helper()
	h := newHome(t)
	if err := os.MkdirAll(h.run, 0o700); err != nil {
		t.Fatal(err)
	}
	s = newService(h.run, 0, &serviceLog{w: io.Discard})
	s.tick = 10 * time.Millisecond
	if change != nil {
		change(s)
	}
	ended = make(chan error, 1)
	started := make(chan struct{})
	go func() { ended <- s.Run(func(*Service) player { close(started); return p }) }()
	select {
	case <-started:
	case err := <-ended:
		t.Fatal("the service didn't start: ", err)
	}
	t.Cleanup(func() { // it ends before its folder goes
		s.stop()
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			t.Error("the service didn't end")
		}
	})
	return s, h.run, ended
}

// slow is a player each of whose commands waits to be let go on, and posts.
type slow struct {
	pretend
	s       *Service
	let     chan struct{}
	posting int
	mu      sync.Mutex
	posted  int
}

func (p *slow) Do(string, []any, *py.Object) error {
	<-p.let
	for range p.posting {
		p.s.Post("prepare", func() { p.mu.Lock(); p.posted++; p.mu.Unlock() })
	}
	return nil
}

// TestACommandThereIsNoRoomFor: its client is told, and it isn't done later.
func TestACommandThereIsNoRoomFor(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	p := &slow{pretend: pretend{state: "idle", index: -1}, let: make(chan struct{})}
	s, dir, _ := within(t, p, func(s *Service) { s.replyWait = 100 * time.Millisecond })
	p.s = s
	var once sync.Once
	let := func() { once.Do(func() { close(p.let) }) }
	defer let()
	done := make(chan bool, cap(s.actions)+1)
	for range cap(s.actions) + 1 { // the player is at the first
		s.actions <- action{what: "seek", do: func() error { p.Do("", nil, nil); done <- true; return nil }}
	}
	conn, err := connect(dir, 5*time.Second)
	if conn == nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	o, err := ask(conn, request("seek", []any{"5"}, nil))
	if err != nil || o.Get("error") != "the background service is busy; try again" || !o.Has("state") {
		t.Error(o, err)
	}
	let()
	for range cap(done) {
		<-done
	}
	if n := len(s.actions); n != 0 {
		t.Error("it's done after all:", n)
	}
}

// TestThePlayerMayPost: from its own goroutine too, however many clients are waiting.
func TestThePlayerMayPost(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	p := &slow{pretend: pretend{state: "idle", index: -1}, let: make(chan struct{}), posting: 300}
	s, dir, _ := within(t, p, nil)
	p.s = s
	var clients sync.WaitGroup
	for range 80 {
		clients.Add(1)
		go func() {
			defer clients.Done()
			conn, err := connect(dir, 10*time.Second)
			if conn == nil {
				t.Error(err)
				return
			}
			conn.SetDeadline(time.Now().Add(20 * time.Second))
			if o, err := ask(conn, request("seek", []any{"5"}, nil)); err != nil || o.Get("ok") != true {
				t.Error(o, err)
			}
		}()
	}
	for end := time.Now().Add(10 * time.Second); len(s.actions) < cap(s.actions); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Error("the queue never filled")
			break
		}
	}
	close(p.let)
	clients.Wait()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		p.mu.Lock()
		n := p.posted
		p.mu.Unlock()
		if n == 80*300 {
			return
		}
		if time.Now().After(end) {
			t.Fatal("only so many were done:", n)
		}
	}
}

// TestAClientOfABusyPlayer gets the state as it is, rather than wait for good.
func TestAClientOfABusyPlayer(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	p := &slow{pretend: pretend{state: "idle", index: -1}, let: make(chan struct{})}
	_, dir, _ := within(t, p, func(s *Service) { s.replyWait = 100 * time.Millisecond })
	defer close(p.let)
	conn, err := connect(dir, 0)
	if conn == nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	o, err := ask(conn, request("pause", nil, nil))
	if err != nil || o.Has("ok") || text(py.AsObject(o.Get("state")).Get("state")) != "idle" {
		t.Error(o, err)
	}
}

// TestASocketThatWasCleanedAway: the one that plays makes another, and commands wait for it.
func TestASocketThatWasCleanedAway(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("", "play", h.path("a.mp4"))
	pid := h.pid()
	if err := os.Remove(socketIn(h.run)); err != nil {
		t.Fatal(err)
	}
	h.ok("", "pause")
	if h.pid() != pid {
		t.Error("it's another service:", h.log())
	}
	h.ok("", "stop")
	if !strings.Contains(h.log(), "its socket was gone; it made another") {
		t.Error(h.log())
	}
}

// TestAnIdleOneWhoseSocketGoesEnds, whenever that is: also between its two looks at it (#783), which
// it's hit in some of these rounds. It doesn't make another, as one that plays does.
func TestAnIdleOneWhoseSocketGoesEnds(t *testing.T) {
	again := 0
	for range 500 {
		t.Run("", func(t *testing.T) {
			s, _, ended := within(t, &pretend{state: "idle", index: -1}, func(s *Service) { s.tick, s.lookEvery = time.Microsecond, 0 })
			time.Sleep(2 * time.Millisecond) // it looks all the time now
			if err := os.Remove(s.socket()); err != nil {
				t.Fatal(err)
			}
			for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
				select {
				case err := <-ended:
					ended <- err // for its cleanup
					return
				default:
				}
				if _, err := os.Stat(s.socket()); err == nil {
					again++
					return
				}
			}
			t.Error("it goes on without a socket")
		})
	}
	if again > 0 {
		t.Errorf("%d of 500 made another", again)
	}
}

// TestOneThatHoldsTheLockOutOfReach: stop says so, and a new service says why it can't start.
func TestOneThatHoldsTheLockOutOfReach(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	if err := os.MkdirAll(h.run, 0o700); err != nil {
		t.Fatal(err)
	}
	s := newService(h.run, 0, &serviceLog{w: io.Discard})
	unlock, err := s.claim(0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := s.claim(0); err != errSilent {
		t.Error("another service:", err)
	}
	h.ok("cast: can't reach the background service that's running, so it goes on as it is\nexit 1", "stop") // after its 8 s
	h.ok("cast: can't reach the background service that's running\nexit 1", "status")
	if !held(h.run) || held(filepath.Join(h.dir, "nothing here")) {
		t.Error("held")
	}
}

// TestOneThatTakesLongToEnd: whoever comes meanwhile waits for it to go, and nothing is done
// twice or lost.
func TestOneThatTakesLongToEnd(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.env = append(h.env, "CASTER_TEST_END=2500")
	h.ok("", "play", h.path("a.mp4"))
	old := h.pid()
	go h.command("quit").Run()
	h.until("it to be ending", func() bool {
		c := h.connect()
		if c == nil {
			return false
		}
		defer c.Close()
		io.WriteString(c, "{\"cmd\": \"hello\"}\n")
		n, _ := c.Read(make([]byte, 1))
		return n == 0
	})
	if out := h.says(h.command("play", h.path("b.mp4"))); out != "" {
		t.Error(out)
	}
	if syscall.Kill(old, 0) == nil {
		t.Error("didn't wait for the old one to go")
	}
	if pid := h.pid(); pid == 0 || pid == old {
		t.Error("started none:", pid)
	}
	h.ok("playing  3:20 / 10:00\n▶  1. b.mp4\n", "status")
}

// TestOneThatNeverEnds is ended, in an upgrade.
func TestOneThatNeverEnds(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.install()
	h.env = append(h.env, "CASTER_TEST_END=600000")
	h.ok("", "play", h.path("a.mp4"))
	old := h.pid()
	h.upgrade()
	if out := h.cast("play", h.path("b.mp4")); !strings.Contains(out, "restarting the background service") || strings.Contains(out, "exit") {
		t.Error(out)
	}
	if pid := h.pid(); pid == 0 || pid == old {
		t.Error("it's", pid, "and was", old)
	}
	syscall.Kill(h.pid(), syscall.SIGKILL)
}

// TestAWholeRuntimeFolderThatWasCleanedAway: the lock went with it, and there's still one service.
func TestAWholeRuntimeFolderThatWasCleanedAway(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.ok("", "play", h.path("a.mp4"))
	pid := h.pid()
	if err := os.RemoveAll(h.run); err != nil {
		t.Fatal(err)
	}
	h.until("its socket", func() bool { return h.pid() != 0 })
	if h.pid() != pid || !held(h.run) {
		t.Error("it's another service, or has no lock")
	}

	// Another that got there first has its place, and the old one ends
	if err := os.RemoveAll(h.run); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.run, 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := newService(h.run, 0, &serviceLog{w: io.Discard}).claim(0)
	if err != nil {
		t.Skip("the old one was faster")
	}
	defer unlock()
	h.until("the old one to end", func() bool { return syscall.Kill(pid, 0) != nil })
}

// TestARuntimeFolderThatCantBeMadeAgain, as after a logout: the video goes on.
func TestARuntimeFolderThatCantBeMadeAgain(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	h := newHome(t)
	h.ok("", "play", h.path("a.mp4"))
	pid, base := h.pid(), filepath.Dir(h.run)
	if err := os.RemoveAll(h.run); err != nil {
		t.Fatal(err)
	}
	os.Chmod(base, 0o500)
	defer os.Chmod(base, 0o700)
	time.Sleep(time.Second)
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("it ended")
	}
	os.Chmod(base, 0o700)
	h.until("its socket", func() bool { return h.pid() == pid })
}

// TestStatusWhileItEnds starts no other.
func TestStatusWhileItEnds(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.env = append(h.env, "CASTER_TEST_END=1500")
	h.ok("", "play", h.path("a.mp4"))
	go h.command("quit").Run()
	h.until("it to be ending", func() bool {
		c := h.connect()
		if c == nil {
			return false
		}
		defer c.Close()
		io.WriteString(c, "{\"cmd\": \"hello\"}\n")
		n, _ := c.Read(make([]byte, 1))
		return n == 0
	})
	h.ok("nothing queued\n", "status")
	if pid := h.pid(); pid != 0 {
		t.Error("there's another:", pid)
	}
}

// TestAskingWhetherThereIsOne: clients that ask at once don't take each other for a service.
func TestAskingWhetherThereIsOne(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(lockIn(dir), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var wrong sync.Map
	var all sync.WaitGroup
	for range 8 {
		all.Add(1)
		go func() {
			defer all.Done()
			for range 500 {
				if held(dir) {
					wrong.Store("held", true)
				}
			}
		}()
	}
	all.Wait()
	if _, is := wrong.Load("held"); is {
		t.Error("there's a service, they say")
	}
}
