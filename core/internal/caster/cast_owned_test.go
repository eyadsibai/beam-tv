//go:build linux || darwin

package caster

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/drivers/chromecast"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
)

// Another sender takes a (simulated) Cast device after our load, and then the caster cleans up by itself:
// theirs must play on (#744). The player, the broadcast, the driver and the wire are the real ones; only
// time is the tests'.

const theirVideo = "http://192.0.2.99/someone-else.mp4"

// receiver is the device, and the caster's screen on it.
type receiver struct {
	t   *testing.T
	sim *castsim.Sim
	on  *between
}

// between is the caster's screen on the device. Something can happen just as it's about to stop it.
type between struct {
	screen
	says *looked // what a look says, when it isn't what the device does
	bug  bool    // Rimokon has a fault, in a look
	gap  func()
	asks int         // stops
	mu   *sync.Mutex // for the above, in a broadcast
	one  sync.Mutex  // the screen does one thing at a time, and the test asks it too
}

func (b *between) lock() func() {
	if b.mu == nil {
		return func() {}
	}
	b.mu.Lock()
	return b.mu.Unlock
}

func (b *between) stop()          { b.stops(b.screen.stop) }
func (b *between) knows(g *given) { b.screen.(*castScreen).knows(g) }

func (b *between) stopOurs() { b.stops(b.screen.stopOurs) }

func (b *between) stops(stop func()) {
	done := b.lock()
	gap := b.gap
	b.asks, b.gap = b.asks+1, nil
	done()
	if gap != nil {
		gap()
	}
	b.one.Lock()
	defer b.one.Unlock()
	stop()
}

func (b *between) place() (float64, bool, float64) {
	b.one.Lock()
	defer b.one.Unlock()
	return b.screen.place()
}

// asked is what the device itself says.
func (b *between) asked() looked {
	b.one.Lock()
	defer b.one.Unlock()
	return b.screen.look()
}

func (b *between) look() looked {
	done := b.lock()
	bug, says := b.bug, b.says
	done()
	if bug {
		panic("a bug")
	}
	if says != nil {
		return *says
	}
	return b.asked()
}

func newReceiver(t *testing.T, f *finder) *receiver {
	t.Helper()
	sim, err := castsim.Start(castsim.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sim.Close() })
	r := &receiver{t: t, sim: sim}
	was := f.cast
	f.cast = func(ctx context.Context, host string) (screen, string, error) {
		if host != "192.0.2.1" {
			return was(ctx, host)
		}
		s, err := chromecast.Connect(ctx, sim.Host())
		if err != nil {
			return nil, "", err
		}
		r.on = &between{screen: &castScreen{s: s, log: func(string, string) {}}}
		return r.on, s.Model, nil
	}
	return r
}

func (r *receiver) set(changes map[string]any) {
	r.t.Helper()
	if err := r.sim.Set(changes); err != nil {
		r.t.Error(err)
	}
}

func (r *receiver) until(what string, is func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); !is(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			r.t.Errorf("waited 10 s for %s", what)
			return
		}
	}
}

// media is what's on the device: its address and state.
func (r *receiver) media() (url, state string) {
	m := py.AsObject(r.sim.State().Get("media"))
	return text(m.Get("content")), text(m.Get("state"))
}

// The ways another sender's video comes.
var takeovers = map[string]func(r *receiver){
	"theirs in the same app": func(r *receiver) {
		r.set(map[string]any{"playing": map[string]any{"url": theirVideo}})
		r.heard()
	},
	"theirs, announced late": func(r *receiver) {
		r.set(map[string]any{"foreign": "load", "delay_foreign_announcement": true})
	},
	"theirs in the app, started again": func(r *receiver) {
		r.set(map[string]any{"app": castv2.MediaReceiver, "playing": map[string]any{"url": theirVideo}})
		r.heard()
	},
}

// heard waits until the caster's connection has been told of theirs.
func (r *receiver) heard() {
	r.t.Helper()
	r.until("the caster to hear of theirs", func() bool { return r.on.asked().taken })
}

// theirs says whether the other sender's video plays on.
func (r *receiver) theirs(how string) {
	r.t.Helper()
	if url, state := r.media(); url != theirVideo || state != "PLAYING" {
		r.t.Errorf("%s: theirs was stopped; on the TV: %q %s (%d stops)", how, url, state, r.on.asks)
	}
}

// queueCleanUps are the queue's ends by itself. Each has a video on the device, and goes up to where it
// stops the TV.
var queueCleanUps = map[string]struct {
	starting bool // before the video has played
	film     string
	end      func(k *table, r *receiver)
}{
	"it never starts": {starting: true, end: func(k *table, r *receiver) {
		k.after(61 * time.Second)
		k.is("error", "The TV didn't start playing. If it never fetched the video, run: rimokon firewall")
	}},
	"the service ends":              {end: func(k *table, r *receiver) { k.End() }},
	"the service ends as it starts": {starting: true, end: func(k *table, r *receiver) { k.End() }},
	"the next video's turn": {end: func(k *table, r *receiver) {
		if url, _ := r.media(); url != theirVideo {
			r.set(map[string]any{"finish": true})
			r.until("the caster to hear of the end", func() bool { return r.on.asked().why == "FINISHED" })
		}
		for range looksIdle {
			k.after(time.Second)
		}
	}},
	"a jump's stream is refused": {film: "old.mp4", end: func(k *table, r *receiver) {
		r.set(map[string]any{"refuse_load": true})
		k.do("seek", nil, "100")
		if k.state != "error" {
			k.t.Errorf("it's %s, %s", k.state, k.message)
		}
	}},
	"it's above 1080p": {starting: true, film: "tall.mp4", end: func(k *table, r *receiver) {
		r.on.says = &looked{state: "STOPPED", why: "ERROR"}
		k.after(time.Second)
		if !k.current().hd {
			k.t.Errorf("it isn't converted: %s, %s", k.state, k.message)
		}
	}},
}

func TestTheQueueLeavesAnothersCastAlone(t *testing.T) {
	for what, c := range queueCleanUps {
		film := c.film
		if film == "" {
			film = "a.mp4"
		}
		on := func(t *testing.T) (*table, *receiver) {
			k := newTable(t)
			k.model = "Chromecast Ultra"
			r := newReceiver(t, k.finder)
			k.do("play", on("192.0.2.1").Set("via", "chromecast"), k.film(film), k.film("b.mp4"))
			k.settle()
			k.is("starting", "Starting on the TV…")
			if c.starting {
				r.on.says = &looked{state: "TRANSITIONING"}
				return k, r
			}
			r.until("it to play", func() bool { k.after(time.Second); return k.state == "playing" })
			k.after(9 * time.Second)
			return k, r
		}
		t.Run(what+"/nobody else", func(t *testing.T) {
			k, r := on(t)
			c.end(k, r)
			if url, state := r.media(); url != "" {
				t.Errorf("ours stays on the TV: %s %s", url, state)
			}
		})
		for how, takes := range takeovers {
			t.Run(what+"/"+how+", as it's stopped", func(t *testing.T) {
				if what == "the next video's turn" && how == "theirs, announced late" {
					t.Skip("the simulator has no late announcement once a video has ended")
				}
				k, r := on(t)
				r.on.gap = func() { takes(r) }
				c.end(k, r)
				r.theirs(how)
			})
			t.Run(what+"/"+how+", before", func(t *testing.T) {
				k, r := on(t)
				if what == "it's above 1080p" {
					t.Skip("the device tells of theirs, not of an error")
				}
				takes(r)
				if how != "theirs, announced late" { // the device says from here what it does
					r.on.says = nil
				}
				c.end(k, r)
				r.theirs(how)
				t.Logf("the queue: %s, %q, at %d", k.state, k.message, k.index)
			})
		}
	}
}

// What somebody asks for goes on as before: it stops whatever is on.
func TestAnAskedStopStopsWhatsOn(t *testing.T) {
	takes := takeovers["theirs in the same app"]
	for _, cmd := range []string{"stop", "clear"} {
		t.Run(cmd, func(t *testing.T) {
			k := newTable(t)
			r := newReceiver(t, k.finder)
			k.do("play", on("192.0.2.1").Set("via", "chromecast"), k.film("a.mp4"))
			k.settle()
			r.until("it to play", func() bool { k.after(time.Second); return k.state == "playing" })
			takes(r)
			k.do(cmd, nil)
			if url, state := r.media(); url != "" {
				t.Errorf("still on: %s %s", url, state)
			}
		})
	}
	t.Run("a broadcast's stop", func(t *testing.T) {
		w, to := newWall(t, "a chromecast cast", "b dlna")
		r := newReceiver(t, w.finder)
		w.do("play", to, w.film("a.mp4"))
		w.until("a to play", func() bool { return text(w.row("a").Get("state")) == "playing" })
		takes(r)
		w.do("stop", nil)
		if url, state := r.media(); url != "" {
			t.Errorf("still on: %s %s", url, state)
		}
	})
}

// The TV isn't heard from for so long that it's lost, and comes back with theirs on it just then.
func TestTheQueueLeavesAnothersCastAloneOnALostTV(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(map[bool]string{false: "nothing said yet", true: "announced"}[both], func(t *testing.T) {
			k := newTable(t)
			r := newReceiver(t, k.finder)
			k.do("play", on("192.0.2.1").Set("via", "chromecast"), k.film("a.mp4"))
			k.settle()
			r.until("it to play", func() bool { k.after(time.Second); return k.state == "playing" })
			k.after(9 * time.Second)
			r.set(map[string]any{"silent": true, "drop": true})
			r.until("the connection to go", func() bool { return r.on.look().state == "?" })
			r.on.gap = func() {
				r.set(map[string]any{"silent": false, "drop": true, "playing": map[string]any{"url": theirVideo}})
				r.until("the connection to come back", func() bool { return r.on.look().state != "?" })
				if both {
					r.heard()
				}
			}
			for range looksLost + 1 {
				k.after(time.Second)
			}
			k.is("stopped", "Lost the TV")
			r.theirs("a lost TV")
		})
	}
}

func TestABroadcastLeavesAnothersCastAlone(t *testing.T) {
	for what, c := range map[string]struct {
		starting bool
		end      func(w *wall, r *receiver)
	}{
		"it never starts": {starting: true, end: func(w *wall, r *receiver) {
			w.pass(61 * time.Second)
			w.until("it to be given up", func() bool { return text(w.row("a").Get("state")) == "error" })
		}},
		"the service ends": {end: func(w *wall, r *receiver) { w.End() }},
		"a fault": {end: func(w *wall, r *receiver) {
			w.put(func() { r.on.bug = true })
			w.until("the fault", func() bool { return text(w.row("a").Get("state")) == "error" })
		}},
	} {
		on := func(t *testing.T) (*wall, *receiver) {
			w, to := newWall(t, "a chromecast cast", "b dlna")
			w.queuePlayer.crash = func(string, any, []byte) {}
			r := newReceiver(t, w.finder)
			made := w.finder.cast
			w.finder.cast = func(ctx context.Context, host string) (screen, string, error) {
				s, model, err := made(ctx, host)
				if err == nil {
					r.on.mu = &w.mu
					if c.starting {
						r.on.says = &looked{state: "TRANSITIONING"}
					}
				}
				return s, model, err
			}
			w.do("play", to, w.film("a.mp4"))
			want := "playing"
			if c.starting {
				want = "starting"
			}
			w.until("a to be "+want, func() bool {
				return text(w.row("a").Get("state")) == want && text(w.row("b").Get("state")) == "playing"
			})
			return w, r
		}
		t.Run(what+"/nobody else", func(t *testing.T) {
			w, r := on(t)
			c.end(w, r)
			if url, state := r.media(); url != "" {
				t.Errorf("ours stays on the TV: %s %s", url, state)
			}
		})
		for how, takes := range takeovers {
			t.Run(what+"/"+how+", as it's stopped", func(t *testing.T) {
				w, r := on(t)
				w.put(func() { r.on.gap = func() { takes(r) } })
				c.end(w, r)
				r.theirs(how)
			})
			t.Run(what+"/"+how+", before", func(t *testing.T) {
				w, r := on(t)
				takes(r)
				if how != "theirs, announced late" {
					w.put(func() { r.on.says = nil })
				}
				c.end(w, r)
				r.theirs(how)
			})
		}
	}
}
