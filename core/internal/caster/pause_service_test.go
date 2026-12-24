package caster

import (
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// running has a service hold the lock, as one does from its start to its end, and answer hello so.
// It ends when it's told to quit, unless it's deaf to that.
func (h *home) running(hello string, deaf bool) (asked chan string, end func()) {
	h.Helper()
	f := h.fake(func(string) string { return hello })
	unlock, err := runtime.Lock(lockIn(h.run), 0)
	if err != nil {
		h.Fatal(err)
	}
	asked = make(chan string, 20)
	go func() {
		for a := range f.asked {
			asked <- a
			if !deaf {
				time.Sleep(50 * time.Millisecond) // it leaves the TV first
				unlock()
			}
		}
	}()
	h.Cleanup(unlock)
	return asked, unlock
}

func answering(state string) string {
	return `{"ok": true, "script": "/nonexistent/cast", "build": "0", "state": "` + state + `"}` + "\n"
}

// A service with nothing on makes way for what mustn't be done under one, and none starts
// meanwhile. One that's playing, or may be, is left alone (#750).
func TestPauseEndsOnlyAServiceWithNothingOn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, hello string
		why         error
	}{
		{"idle", answering("idle"), nil},
		{"stopped", answering("stopped"), nil},
		{"failed", answering("error"), nil},
		{"from before hello, idle", `{"error": "unknown command 'hello'", "state": {"state": "idle"}}` + "\n", nil},
		{"preparing", answering("preparing"), ErrPlaying},
		{"starting", answering("starting"), ErrPlaying},
		{"playing", answering("playing"), ErrPlaying},
		{"paused", answering("paused"), ErrPlaying},
		{"a state this client doesn't know", answering("rewinding"), ErrServiceStays},
		{"not a service's answer", "nonsense\n", ErrServiceStays},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHome(t)
			asked, _ := h.running(tc.hello, false)
			resume, err := h.client(io.Discard).pause(2 * time.Second)
			if !errors.Is(err, tc.why) {
				t.Fatalf("%v, not %v", err, tc.why)
			}
			if tc.why != nil {
				if resume != nil || len(asked) > 0 {
					t.Errorf("it was told %q", <-asked)
				}
				return
			}
			if !held(h.run) {
				t.Error("a service could start")
			}
			resume()
			if held(h.run) {
				t.Error("none can start after it")
			}
		})
	}
}

// One that's ending is waited for; so is one that hasn't come to its socket yet, then it's told
// to end. One that does neither is said to be there.
func TestPauseWaitsForAServiceThatsOnItsWay(t *testing.T) {
	t.Parallel()
	t.Run("ending", func(t *testing.T) {
		t.Parallel()
		h := newHome(t)
		_, end := h.running("", true) // it hangs up without a word
		time.AfterFunc(700*time.Millisecond, end)
		resume, err := h.client(io.Discard).pause(5 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		resume()
	})
	t.Run("starting", func(t *testing.T) {
		t.Parallel()
		h := newHome(t)
		f := make(chan chan string, 1)
		unlock, err := runtime.Lock(lockIn(h.runFolder()), 0)
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(700*time.Millisecond, func() {
			s := h.fake(func(string) string { return answering("idle") })
			f <- s.asked
			<-s.asked
			unlock()
		})
		resume, err := h.client(io.Discard).pause(5 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		resume()
	})
	t.Run("neither", func(t *testing.T) {
		t.Parallel()
		h := newHome(t)
		unlock, err := runtime.Lock(lockIn(h.runFolder()), 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		if _, err := h.client(io.Discard).pause(time.Second); !errors.Is(err, ErrServiceStays) {
			t.Errorf("%v", err)
		}
	})
	t.Run("told, and it stays", func(t *testing.T) {
		t.Parallel()
		h := newHome(t)
		h.running(answering("idle"), true)
		if _, err := h.client(io.Discard).pause(time.Second); !errors.Is(err, ErrServiceStays) {
			t.Errorf("%v", err)
		}
	})
}

// One that takes the client in and says nothing isn't waited for past Pause's own time.
func TestPauseGivesUpInTime(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	unlock, err := runtime.Lock(lockIn(h.runFolder()), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	l, err := net.Listen("unix", socketIn(h.run))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	c := h.client(io.Discard)
	c.helloWait = 10 * time.Second
	begun := time.Now()
	if _, err := c.pause(time.Second); !errors.Is(err, ErrServiceStays) {
		t.Errorf("%v, not %v", err, ErrServiceStays)
	}
	if took := time.Since(begun); took > 5*time.Second {
		t.Errorf("it took %s", took)
	}
}

// A window that has cast watch running starts another service as soon as the first has ended: that
// one makes way too.
func TestPauseIsntOutrunByAClient(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	stop := make(chan struct{})
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		for {
			select {
			case <-stop:
				return
			default:
				h.command("watch").Run()
			}
		}
	}()
	defer func() { close(stop); h.command("quit").Run(); <-watching }()
	h.until("the service", func() bool { return held(h.run) })
	for range 3 {
		resume, err := h.client(io.Discard).pause(10 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		if conn, _ := connect(h.run, 0); conn != nil {
			conn.Close()
			t.Error("a service came up meanwhile")
		}
		resume()
		h.until("the service again", func() bool {
			conn, _ := connect(h.run, 0)
			if conn != nil {
				conn.Close()
			}
			return conn != nil
		})
	}
}

// runFolder is the runtime folder, made as the first service makes it.
func (h *home) runFolder() string {
	h.Helper()
	if err := os.MkdirAll(h.run, 0o700); err != nil {
		h.Fatal(err)
	}
	return h.run
}

// asks sends the service of this folder a request, and gives the answer: nil when it hangs up.
func asks(t *testing.T, dir string, req *py.Object) (*py.Object, error) {
	t.Helper()
	conn, err := connect(dir, 5*time.Second)
	if conn == nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	o, err := ask(conn, req)
	if err == nil && len(o.Keys) == 0 {
		return nil, nil
	}
	return o, err
}

// Told to quit unless something is on, a service decides that among its commands: a video that was
// asked for first plays on, and one asked for after it isn't begun, and its client knows. The
// user's own quit ends it either way.
func TestAQuitUnlessSomethingIsOn(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	play := func(p *pretend) func() error {
		return func() error { return p.Do("play", []any{"a.mp4"}, py.NewObject()) }
	}
	// at has the service do these in one go, as they came while it was at something else
	at := func(t *testing.T, s *Service, first ...action) (begin func()) {
		t.Helper()
		let, busy := make(chan struct{}), make(chan struct{})
		s.actions <- action{what: "seek", do: func() error { close(busy); <-let; return nil }}
		<-busy
		for _, a := range first {
			s.actions <- a
		}
		begin = sync.OnceFunc(func() { close(let) })
		t.Cleanup(begin) // before the service is waited for
		return begin
	}
	waits := func(t *testing.T, s *Service, n int) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); len(s.actions) < n; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%d commands wait, want %d", len(s.actions), n)
			}
		}
	}
	t.Run("a video asked for first", func(t *testing.T) {
		p := &pretend{state: "idle", index: -1}
		s, dir, ended := within(t, p, nil)
		begin := at(t, s, action{what: "play", do: play(p)})
		answer := make(chan *py.Object, 1)
		go func() { o, _ := asks(t, dir, quitUnlessOn(time.Now().Add(time.Minute))); answer <- o }()
		waits(t, s, 2)
		begin()
		if o := <-answer; o.Get("ok") == true || text(o.Get("error")) == "" || text(py.AsObject(o.Get("state")).Get("state")) != "playing" {
			t.Errorf("it said %v", o)
		}
		if o, err := asks(t, dir, request("status", nil, nil)); err != nil || text(py.AsObject(o.Get("state")).Get("state")) != "playing" {
			t.Errorf("then %v, %v", o, err)
		}
		conn, err := connect(dir, 5*time.Second)
		if conn == nil {
			t.Fatal(err)
		}
		defer conn.Close() // its answer is the end of the service's process, which is this one
		io.WriteString(conn, py.Dumps(request("quit", nil, nil), true)+"\n")
		select {
		case err := <-ended:
			ended <- err // for the cleanup
		case <-time.After(10 * time.Second):
			t.Error("the user's own quit didn't end it")
		}
	})
	t.Run("a video asked for after it", func(t *testing.T) {
		var told []chan *py.Object
		for range 10 { // whichever a select would take first
			p := &pretend{state: "idle", index: -1}
			s, dir, ended := within(t, p, func(s *Service) { s.replyWait = 3 * time.Second })
			begin := at(t, s)
			quit, played := make(chan *py.Object, 1), make(chan *py.Object, 1)
			go func() { o, _ := asks(t, dir, quitUnlessOn(time.Now().Add(time.Minute))); quit <- o }()
			waits(t, s, 1)
			go func() { o, _ := asks(t, dir, request("play", []any{"a.mp4"}, nil)); played <- o }()
			waits(t, s, 2)
			begin()
			if err := <-ended; err != nil {
				t.Error(err)
			}
			ended <- nil
			if p.state != "idle" {
				t.Errorf("the player is %s", p.state)
			}
			told = append(told, quit, played)
		}
		for _, client := range told { // hung up on: at once when the service is a process of its own
			if o := <-client; o != nil {
				t.Errorf("a client was told %v", o)
			}
		}
	})
}

// A video that starts between what the service says and its end plays on: Pause says so. (v0.12.0's
// service knows no condition, and ends.)
func TestPauseLeavesAVideoThatHasJustStarted(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	p := &pretend{state: "idle", index: -1}
	s, dir, _ := within(t, p, nil)
	let, busy := make(chan struct{}), make(chan struct{})
	begin := sync.OnceFunc(func() { close(let) })
	t.Cleanup(begin)
	s.actions <- action{what: "seek", do: func() error { close(busy); <-let; return nil }}
	<-busy
	s.actions <- action{what: "play", do: func() error { return p.Do("play", []any{"a.mp4"}, py.NewObject()) }}
	paused := make(chan error, 1)
	go func() {
		_, err := (&client{dir: dir, helloWait: 5 * time.Second}).pause(10 * time.Second)
		paused <- err
	}()
	for end := time.Now().Add(10 * time.Second); len(s.actions) < 2; time.Sleep(time.Millisecond) { // it's been told
		if time.Now().After(end) {
			t.Error("it isn't among the commands")
			break
		}
	}
	begin()
	if err := <-paused; !errors.Is(err, ErrPlaying) {
		t.Errorf("%v, not %v", err, ErrPlaying)
	}
	if o, err := asks(t, dir, request("status", nil, nil)); err != nil || text(py.AsObject(o.Get("state")).Get("state")) != "playing" {
		t.Errorf("then %v, %v", o, err)
	}
}

// One that's held up by something slow until Pause has given up isn't ended by it afterwards: what
// it was told is still among its commands, and is too late (#775).
func TestPauseThatGaveUpEndsNothingLater(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s, dir, ended := within(t, &pretend{state: "idle", index: -1}, nil)
	let, busy := make(chan struct{}), make(chan struct{})
	begin := sync.OnceFunc(func() { close(let) })
	t.Cleanup(begin)
	s.actions <- action{what: "seek", do: func() error { close(busy); <-let; return nil }}
	<-busy
	if _, err := (&client{dir: dir, helloWait: 5 * time.Second}).pause(time.Second); !errors.Is(err, ErrServiceStays) {
		t.Fatalf("%v, not %v", err, ErrServiceStays)
	}
	if len(s.actions) != 1 {
		t.Fatalf("%d commands wait, want the quit", len(s.actions))
	}
	begin()
	done := make(chan struct{})
	s.actions <- action{what: "seek", do: func() error { close(done); return nil }}
	select {
	case <-done:
	case err := <-ended:
		ended <- err // for the cleanup
		t.Fatal("it ended, though Pause had given up on it")
	case <-time.After(10 * time.Second):
		t.Fatal("it does nothing more")
	}
	if o, err := asks(t, dir, request("status", nil, nil)); err != nil || o.Get("ok") != true {
		t.Errorf("then %v, %v", o, err)
	}
}
