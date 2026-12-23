package caster

import (
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/runtime"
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
