package caster

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// looksOnly is a player that's in one state for good, and ends the service after so many looks: a test
// of when the service ends by itself needs no clock then.
type looksOnly struct {
	s     *Service
	is    status
	looks int
}

func (p *looksOnly) Do(string, []any, *py.Object) error { return nil }
func (p *looksOnly) Status() status                     { return p.is }
func (p *looksOnly) End()                               {}
func (p *looksOnly) Poll() {
	if p.looks--; p.looks == 0 {
		p.s.stop()
	}
}

// A queue that only waits, paused, for someone to go on with it doesn't keep the service past its idle
// hour. A video that's paused on a TV does, and so does somebody who watches (#788), but not one who
// only listens (#818).
func TestAQueueThatWaitsDoesntKeepTheService(t *testing.T) {
	for _, c := range []struct {
		name    string
		state   string
		waits   bool
		watched string // by whom
		ends    bool   // by itself
	}{
		{"it waits", "paused", true, "", true},
		{"it waits, and is watched", "paused", true, "a window", false},
		{"it waits, and is listened to", "paused", true, "a listener", true},
		{"it waits, and is watched and listened to", "paused", true, "a window, a listener", false},
		{"paused on a TV", "paused", false, "a listener", false},
		{"playing", "playing", false, "", false},
		{"stopped", "stopped", false, "", true},
		{"stopped, and listened to", "stopped", false, "a listener", true},
		{"stopped, and watched", "stopped", false, "a window", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			var said bytes.Buffer
			s := newService(t.TempDir(), 0, &serviceLog{w: &said})
			s.tick, s.idleEnd, s.lookEvery = time.Millisecond, 0, time.Hour
			s.asked.Store(true)
			s.player = &looksOnly{s: s, is: status{State: py.NewObject().Set("state", c.state), waits: c.waits}, looks: 20}
			s.lastLine = py.Dumps(s.player.Status().State, true) + "\n" // so that no watcher need be told
			for who, only := range map[string]bool{"a window": false, "a listener": true} {
				if strings.Contains(c.watched, who) {
					s.watchers = append(s.watchers, watcher{listens: only})
				}
			}
			s.loop()
			if ended := strings.Contains(said.String(), "idle for an hour; exiting"); ended != c.ends {
				t.Errorf("it ended by itself: %t, want %t; it said %q", ended, c.ends, said.String())
			}
		})
	}
}

// Nor does it keep one that no client came for, or whose install was upgraded: the next has it (#829).
func TestAServiceThatIsntNeededEndsUnderAQueueThatWaits(t *testing.T) {
	for _, waits := range []bool{true, false} {
		for _, why := range []string{"no client came", "this install of cast is gone or was upgraded"} {
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			var said bytes.Buffer
			s := newService(t.TempDir(), 0, &serviceLog{w: &said})
			s.tick, s.lookEvery = time.Millisecond, 0
			if s.self = (install{Script: "/nonexistent/cast", Build: "1"}); why == "no client came" {
				s.aloneEnd = 0
			} else {
				s.asked.Store(true)
			}
			s.player = &looksOnly{s: s, is: status{State: py.NewObject().Set("state", "paused"), waits: waits}, looks: 20}
			s.loop()
			if ended := strings.Contains(said.String(), why+"; exiting"); ended != waits {
				t.Errorf("it waits: %t. It ended as %s: %t; it said %q", waits, why, ended, said.String())
			}
		}
	}
}

// The player says when the queue only waits: not when a TV has its video, paused. Clients are told it
// too, next to a state that's paused all the same, as a jump is refused then (#819).
func TestThePlayerSaysThatItsQueueOnlyWaits(t *testing.T) {
	k, _ := shortOne(t, "a.mp4", "b.mp4")
	says := func(want bool) {
		t.Helper()
		st := k.Status()
		if told, is := st.State.Get("waiting").(bool); st.waits != want || !is || told != want {
			t.Errorf("%s: it waits: %t, and clients are told %v; want %t", k.state, st.waits, st.State.Get("waiting"), want)
		}
	}
	k.is("paused", "")
	says(true)
	k.do("resume", nil)
	k.settle()
	says(false)
	k = newTable(t)
	k.plays(on("192.0.2.1"), k.film("a.mp4"))
	says(false)
	k.do("pause", nil)
	k.is("paused", "")
	says(false)
}

// Once the service has ended under a queue that waits, nothing of that is lost: a new one waits at the
// same video, and a resume starts it on the same TV, not on the one that the command names (#829).
func TestAQueueThatWaitedGoesOnInANewService(t *testing.T) {
	k, _ := shortOne(t, "a.mp4", "b.mp4", "c.mp4")
	k.is("paused", "")
	k.End()
	k.begin()
	k.is("paused", "")
	if st := k.Status(); !st.waits || st.TV != "tv1" || st.Via != "chromecast" {
		t.Errorf("a new one waits: %t, for %q over %s; want tv1 over chromecast", st.waits, st.TV, st.Via)
	}
	// What status says with no service is what clients of a new one are told, field for field
	if saved, says := py.Dumps(savedQueue(k.dir), true), py.Dumps(k.Status().State, true); saved != says {
		t.Errorf("with no service, status says\n%s\na new one says\n%s", saved, says)
	}
	if k.index != 1 || len(k.items) != 3 {
		t.Fatalf("a new one is at %d of %d, want 1 of 3", k.index, len(k.items))
	}
	k.do("resume", on("192.0.2.2"))
	k.settle()
	k.is("starting", "Starting on the TV…")
	if tv := k.tvs["192.0.2.1"]; k.index != 1 || tv.last.title != "b.mp4" {
		t.Errorf("it started %d, %q, want b.mp4", k.index, tv.last.title)
	}
	if note := k.Note(); note != "" || k.tv.host != "192.0.2.1" {
		t.Errorf("it's at %s, and said %q", k.tv.host, note)
	}
}

// With no service, status says what's queued: that's kept, and a resume goes on with it.
func TestStatusWithNoServiceSaysWhatIsQueued(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	if err := os.MkdirAll(h.state, 0o700); err != nil {
		t.Fatal(err)
	}
	queue := filepath.Join(h.state, "queue.json")
	const kept = `{"items": [{"src": "/v/a.mp4", "kind": "file", "title": "a.mp4"}, {"src": "/v/b.mp4", "kind": "file", "title": "b.mp4"}], "index": 1}`
	if err := os.WriteFile(queue, []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ok("idle\n   1. a.mp4\n▶  2. b.mp4\n", "status")
	v, err := py.Load([]byte(h.cast("status", "--json")))
	st := py.AsObject(v)
	if err != nil || text(st.Get("state")) != "idle" || number(st.Get("index")) != 1 || text(st.Get("title")) != "b.mp4" || number(st.Get("position")) != 0 {
		t.Errorf("status --json says %s, %v", py.Dumps(v, true), err)
	}
	if h.pid() != 0 {
		t.Error("status started a service")
	}
	if now, _ := os.ReadFile(queue); string(now) != kept {
		t.Errorf("status changed the queue's file: %s", now)
	}
	for _, none := range []string{`{"items": [], "index": -1}`, "nonsense"} {
		if err := os.WriteFile(queue, []byte(none), 0o600); err != nil {
			t.Fatal(err)
		}
		h.ok("nothing queued\n", "status")
	}
}

// A waiting queue whose file couldn't be written keeps the service, which has the only whole copy, until
// it can be: the service tries again as it waits, and as it ends.
func TestAQueueThatWaitsAndIsntKept(t *testing.T) {
	for _, ends := range []bool{false, true} {
		k, _ := shortOne(t, "a.mp4", "b.mp4")
		file := k.queueFile
		k.queueFile = filepath.Join(k.film("a file"), "queue.json")
		k.do("add", on("192.0.2.1"), k.film("c.mp4"))
		k.Poll()
		if st := k.Status(); st.waits || !py.Truthy(st.State.Get("waiting")) {
			t.Errorf("not kept, the service may end: %t; clients are told that it waits: %v", st.waits, st.State.Get("waiting"))
		}
		k.queueFile = file // the disk has room again
		if ends {
			k.End()
		} else if k.Poll(); !k.Status().waits {
			t.Error("kept again, it still keeps the service")
		}
		if queue, _ := savedQueue(k.dir).Get("queue").([]any); len(queue) != 3 {
			t.Errorf("its file has %d videos, want 3 (as it ended: %t)", len(queue), ends)
		}
	}
}
