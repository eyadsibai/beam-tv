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

	"github.com/eyadsibai/beam-tv/core/internal/py"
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
	conn, err := c.open()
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
	<-started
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
	for len(s.actions) < cap(s.actions) {
		time.Sleep(time.Millisecond)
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
	if !held(h.run) || held(filepath.Join(h.dir, "nothing here")) {
		t.Error("held")
	}
}
