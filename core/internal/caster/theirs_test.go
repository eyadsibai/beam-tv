//go:build linux || darwin

package caster

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/drivers/chromecast"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
	simdlna "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

const elsewhere = "Something else was started on the TV"

// onCast has the first of two videos play on a (simulated) Cast device.
func onCast(t *testing.T, films ...string) (*table, *receiver) {
	t.Helper()
	k := newTable(t)
	k.model = "Chromecast Ultra"
	r := newReceiver(t, k.finder)
	for i, f := range films {
		films[i] = k.film(f)
	}
	k.do("play", on("192.0.2.1").Set("via", "chromecast"), films...)
	k.settle()
	r.until("it to play", func() bool { k.after(time.Second); return k.state == "playing" })
	k.after(9 * time.Second)
	return k, r
}

// ends has the video on it end, up to where the queue gets the next one ready.
func (r *receiver) ends(k *table) {
	r.t.Helper()
	r.set(map[string]any{"finish": true})
	r.until("the caster to hear of the end", func() bool { return r.on.asked().why == "FINISHED" })
	for range looksIdle {
		k.after(time.Second)
	}
	if k.state != "preparing" || k.index != 1 {
		r.t.Fatalf("the queue is %s, at %d", k.state, k.index)
	}
}

// Another sender's video starts while the queue's next one is being got ready: it plays on (#823).
func TestTheQueuesNextVideoLeavesAnothersCastAlone(t *testing.T) {
	takes := map[string]func(r *receiver){
		"another app": func(r *receiver) { r.set(map[string]any{"foreign": "app"}) },
	}
	for how, take := range takeovers {
		if how == "theirs, announced late" { // the simulator has none once a video has ended
			take = func(r *receiver) { r.set(map[string]any{"playing": map[string]any{"url": theirVideo}}) }
		}
		takes[how] = take
	}
	for how, take := range takes {
		t.Run(how, func(t *testing.T) {
			k, r := onCast(t, "a.mp4", "b.mp4")
			r.ends(k)
			take(r)
			k.settle()
			k.is("stopped", elsewhere)
			if k.index != 1 {
				t.Errorf("the queue is at %d", k.index)
			}
			if how == "another app" {
				if !r.on.asked().taken {
					t.Error("theirs was replaced")
				}
			} else {
				r.theirs(how)
			}
			k.do("resume", nil) // asked for, it replaces that
			k.settle()
			k.is("starting", "Starting on the TV…")
			if url, _ := r.media(); !strings.HasSuffix(url, "/b.mp4") {
				t.Errorf("on the device: %q", url)
			}
		})
	}
	t.Run("nobody else", func(t *testing.T) {
		k, r := onCast(t, "a.mp4", "b.mp4")
		r.ends(k)
		k.settle()
		k.is("starting", "Starting on the TV…")
		if url, _ := r.media(); !strings.HasSuffix(url, "/b.mp4") {
			t.Errorf("on the device: %q", url)
		}
	})
	// A video that somebody asks for replaces what's on
	for _, cmd := range []string{"next", "jump"} {
		t.Run(cmd, func(t *testing.T) {
			k, r := onCast(t, "a.mp4", "b.mp4")
			args := []string{"2"}
			if cmd == "next" {
				args = nil
			}
			k.do(cmd, nil, args...)
			r.set(map[string]any{"playing": map[string]any{"url": theirVideo}})
			k.settle()
			if url, _ := r.media(); !strings.HasSuffix(url, "/b.mp4") {
				t.Errorf("on the device: %q (%s, %s)", url, k.state, k.message)
			}
		})
	}
}

// The same for a video that's converted to 1080p, as the device couldn't play it.
func TestAConvertedVideoLeavesAnothersCastAlone(t *testing.T) {
	for _, theirs := range []bool{true, false} {
		t.Run(fmt.Sprintf("theirs %t", theirs), func(t *testing.T) {
			k := newTable(t)
			k.model = "Chromecast Ultra"
			r := newReceiver(t, k.finder)
			k.do("play", on("192.0.2.1").Set("via", "chromecast"), k.film("tall.mp4"))
			k.settle()
			r.on.says = &looked{state: "STOPPED", why: "ERROR"}
			k.after(time.Second)
			if k.state != "preparing" || !k.current().hd {
				t.Fatalf("it isn't converted: %s, %s", k.state, k.message)
			}
			r.on.says = nil
			if theirs {
				r.set(map[string]any{"playing": map[string]any{"url": theirVideo}})
			}
			k.settle()
			if theirs {
				k.is("stopped", elsewhere)
				r.theirs("the converted video")
			} else {
				k.is("starting", "Starting on the TV…")
			}
		})
	}
}

// But one whose first try the device refused was asked to replace what's on, which it hasn't yet.
func TestAConvertedVideoThatWasRefusedFirstReplacesWhatsOn(t *testing.T) {
	k := newTable(t)
	k.model = "Chromecast Ultra"
	r := newReceiver(t, k.finder)
	r.set(map[string]any{"playing": map[string]any{"url": theirVideo}, "refuse_load": true})
	k.do("play", on("192.0.2.1").Set("via", "chromecast"), k.film("tall.mp4"))
	for !k.current().hd {
		(<-k.posted)()
	}
	r.set(map[string]any{"refuse_load": false})
	k.settle()
	k.is("starting", "Starting on the TV…")
}

// A stop that was held back for a newer video, which the TV then didn't take, is owed to the older
// one: it stops that, from another connection, and nobody else's.
func TestAStopThatsOwedLeavesAnothersCastAlone(t *testing.T) {
	for _, theirs := range []bool{true, false} {
		t.Run(fmt.Sprintf("theirs %t", theirs), func(t *testing.T) {
			sim, err := castsim.Start(castsim.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sim.Close() })
			all := turns{}
			connect := func() *inTurn {
				s, err := chromecast.Connect(t.Context(), sim.Host())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(s.Close)
				return all.screen("tv", &castScreen{s: s, log: func(string, string) {}}).(*inTurn)
			}
			old, next := connect(), connect()
			if err := old.load(handed{url: "http://192.0.2.9/file/token/a.mp4"}); err != nil {
				t.Fatal(err)
			}
			next.turn.loading <- struct{}{}
			ctx, cancel := context.WithCancel(context.Background())
			tried := make(chan error)
			go func() { tried <- next.load(handed{url: "http://192.0.2.9/file/other/b.mp4", until: ctx}) }()
			for now := 0; now != 2; time.Sleep(time.Millisecond) {
				next.turn.mu.Lock()
				now = next.turn.now
				next.turn.mu.Unlock()
			}
			old.stop() // held back
			if theirs {
				if err := sim.Set(map[string]any{"playing": map[string]any{"url": theirVideo}}); err != nil {
					t.Fatal(err)
				}
				c := next.screen.(*castScreen)
				(&receiver{t: t}).until("the newer screen to hear of theirs", func() bool { c.look(); return text(c.last.Get("content")) == theirVideo })
			}
			cancel()
			if err := <-tried; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			<-next.turn.loading
			r := &receiver{t: t, sim: sim}
			if url, state := r.media(); theirs && (url != theirVideo || state != "PLAYING") || !theirs && url != "" {
				t.Errorf("theirs %v: on the device: %q %s", theirs, url, state)
			}
		})
	}
}

// ---------- DLNA ----------

// renderer is a (simulated) DLNA TV, and the caster's real screen on it.
type renderer struct {
	t   *testing.T
	sim *simdlna.Sim
}

func newRenderer(t *testing.T, f *finder) *renderer {
	t.Helper()
	simtest.Alone(t)
	sim, err := simdlna.Start(simdlna.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sim.Close() })
	was := f.dlna
	f.dlna = func(ctx context.Context, host string, port int) (screen, error) {
		if host != "192.0.2.2" {
			return was(ctx, host, port)
		}
		p, err := dlna.FindPlayer(ctx, sim.Host(), port)
		if err != nil {
			return nil, err
		}
		return &dlnaScreen{p: p}, nil
	}
	return &renderer{t, sim}
}

// takes has somebody else play theirs.
func (r *renderer) takes() {
	r.sim.Do("SetAVTransportURI", "<CurrentURI>"+theirVideo+"</CurrentURI>")
	r.sim.Do("Play", "")
}

func (r *renderer) stops() (n int) {
	for _, a := range r.sim.State().Actions {
		if a == "Stop" {
			n++
		}
	}
	return n
}

// onDLNA has the first of these play on a TV, or start there.
func onDLNA(t *testing.T, starting bool, films ...string) (*table, *renderer) {
	t.Helper()
	k := newTable(t)
	r := newRenderer(t, k.finder)
	if starting {
		r.sim.SaysLoading("TRANSITIONING")
	}
	for i, f := range films {
		films[i] = k.film(f)
	}
	k.do("play", on("192.0.2.2"), films...)
	k.settle()
	k.is("starting", "Starting on the TV…")
	(&receiver{t: t}).until("Play", func() bool { return slices.Contains(r.sim.State().Actions, "Play") })
	if !starting {
		(&receiver{t: t}).until("it to play", func() bool { k.after(time.Second); return k.state == "playing" })
		k.after(9 * time.Second)
	}
	return k, r
}

// The ends that nobody asked for stop our video, and leave somebody else's alone (#824).
func TestTheQueueLeavesAnothersVideoOnADLNATVAlone(t *testing.T) {
	for what, c := range map[string]struct {
		starting bool
		end      func(k *table)
	}{
		"it never starts": {true, func(k *table) {
			k.after(61 * time.Second)
			if k.state != "error" {
				k.t.Errorf("it's %s, %s", k.state, k.message)
			}
		}},
		"the service ends": {false, func(k *table) { k.End() }},
	} {
		t.Run(what+"/nobody else", func(t *testing.T) {
			k, r := onDLNA(t, c.starting, "a.mp4")
			was := r.stops()
			c.end(k)
			if st := r.sim.State(); st.State != "STOPPED" || r.stops() != was+1 {
				t.Errorf("ours stays on: %s, %q", st.State, st.Actions)
			}
		})
		t.Run(what+"/theirs", func(t *testing.T) {
			k, r := onDLNA(t, c.starting, "a.mp4")
			r.takes()
			c.end(k)
			if st := r.sim.State(); st.State != "PLAYING" || st.URI != theirVideo {
				t.Errorf("theirs was stopped: %s, %q", st.State, st.Actions)
			}
		})
	}
	// Somebody's own stop goes to whatever is on, as before
	k, r := onDLNA(t, false, "a.mp4")
	r.takes()
	k.do("stop", nil)
	if st := r.sim.State(); st.State != "STOPPED" {
		t.Errorf("the stop didn't go out: %s", st.State)
	}
}

// A TV may name what's on another way than it was told. Ours is known by the part of its address that
// only this service has; what can't be told to be ours is left alone.
func TestHowADLNATVNamesWhatsOn(t *testing.T) {
	for name, c := range map[string]struct {
		as    func(uri string) string
		stops bool
	}{
		"as it was told":              {func(u string) string { return u }, true},
		"in other words":              {func(u string) string { return strings.Replace(url.QueryEscape(u), "%2F", "/", -1) }, true},
		"by the host's name":          {func(u string) string { p, _ := url.Parse(u); p.Host = "computer.local:80"; return p.String() }, true},
		"with a note after it":        {func(u string) string { return u + "?x=1" }, true},
		"not at all":                  {func(string) string { return "" }, false},
		"it can't":                    {func(string) string { return "NOT_IMPLEMENTED" }, false},
		"by the file's name alone":    {func(u string) string { return u[strings.LastIndexByte(u, '/')+1:] }, false},
		"by what's before the folder": {func(u string) string { return u[:strings.Index(u, "/file/")] }, false},
	} {
		t.Run(name, func(t *testing.T) {
			k, r := onDLNA(t, false, "a.mp4")
			r.sim.Names(c.as)
			was := r.stops()
			k.End()
			if got := r.stops() == was+1; got != c.stops {
				t.Errorf("stopped: %v (named %q)", got, c.as(r.sim.State().URI))
			}
		})
	}
}

// A TV that says nothing has no more than a service's end may take.
func TestADLNATVThatDoesntSayWhatsOnIsntWaitedFor(t *testing.T) {
	k, r := onDLNA(t, false, "a.mp4")
	if err := r.sim.Set(map[string]any{"power": "off"}); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	k.letGo()
	if took := time.Since(began); took > endWait {
		t.Errorf("it took %s", took)
	}
}

// A conversion's jump gives the TV a new address. One that didn't take it has the old one still.
func TestTheVideoBeforeAJumpIsOursToo(t *testing.T) {
	g := &given{}
	old := "http://192.0.2.9:8765/stream/abcdefghijklmnop/video.mkv?t=0&n=1"
	g.add(old, "abcdefghijklmnop")
	g.add("http://192.0.2.9:8765/stream/qrstuvwxyzABCDEF/video.mkv?t=60&n=2", "qrstuvwxyzABCDEF")
	g.add("https://example.org/film.mp4", "")
	for uri, want := range map[string]bool{
		old: true, simkit.EscapeXML(old): true, "https://example.org/film.mp4": true,
		"https://example.org/film.mp4?x": false, "https://example.org/other.mp4": false, "": false, theirVideo: false,
	} {
		if g.ours(uri) != want {
			t.Errorf("%q: %v", uri, !want)
		}
	}
	for range 100 {
		g.add("http://192.0.2.9/more", "")
	}
	if len(g.of) > 20 || g.ours(old) {
		t.Errorf("it remembers %d", len(g.of))
	}
}

// Somebody else's video starts on a DLNA TV while the queue's next one is being got ready.
func TestTheQueuesNextVideoLeavesAnothersOnADLNATVAlone(t *testing.T) {
	for name, c := range map[string]struct {
		then  func(r *renderer)
		plays bool // ours does
	}{
		"theirs":              {then: (*renderer).takes},
		"theirs, paused":      {then: func(r *renderer) { r.takes(); r.sim.Do("Pause", "") }},
		"theirs, over again":  {then: func(r *renderer) { r.takes(); r.sim.Do("Stop", "") }, plays: true},
		"nobody else":         {then: func(*renderer) {}, plays: true},
		"theirs, not said so": {then: func(r *renderer) { r.takes(); r.sim.Names(func(string) string { return "" }) }, plays: true},
	} {
		t.Run(name, func(t *testing.T) {
			k, r := onDLNA(t, false, "a.mp4", "b.mp4")
			k.on.length = 600
			k.pos.at = 595
			r.sim.Ends(595)
			for range looksIdle {
				k.after(time.Second)
			}
			if k.state != "preparing" || k.index != 1 {
				t.Fatalf("the queue is %s, at %d", k.state, k.index)
			}
			c.then(r)
			k.settle()
			if ours := strings.HasSuffix(r.sim.State().URI, "/b.mp4"); ours != c.plays {
				t.Errorf("on the TV: %q (%s, %s)", r.sim.State().URI, k.state, k.message)
			}
			if !c.plays {
				k.is("stopped", elsewhere)
			}
		})
	}
}

// A TV that held Play is stopped once more when it answers, as it may start playing after all: that
// stop mustn't take somebody else's video, started since the first.
func TestTheSecondStopLeavesAnothersVideoAlone(t *testing.T) {
	for _, theirs := range []bool{true, false} {
		t.Run(fmt.Sprintf("theirs %t", theirs), func(t *testing.T) {
			simtest.Alone(t)
			var seen atomic.Bool
			held, holds := make(chan bool), make(chan bool)
			sim, err := simdlna.Start(simdlna.Options{AfterSOAP: func(action, _ string) {
				if action == "Play" && !seen.Swap(true) {
					held <- true
					<-holds
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			p, err := dlna.FindPlayer(t.Context(), sim.Host(), 0)
			if err != nil {
				t.Fatal(err)
			}
			all := turns{}
			s := all.screen("tv", &dlnaScreen{p: p})
			if err := s.load(handed{url: "http://192.0.2.9/file/abcdefghijklmnop/a.mp4", token: "abcdefghijklmnop", mime: "video/mp4"}); err != nil {
				t.Fatal(err)
			}
			<-held
			s.stop()
			r := &renderer{t, sim}
			if theirs {
				r.takes()
			} else {
				sim.Do("Play", "") // its player comes up only now
			}
			was := len(sim.State().Actions)
			holds <- true
			(&receiver{t: t}).until("the TV to be asked", func() bool { return len(sim.State().Actions) > was })
			if theirs {
				time.Sleep(100 * time.Millisecond) // for a stop that mustn't come
			} else {
				(&receiver{t: t}).until("the second stop", func() bool { return sim.State().State == "STOPPED" })
			}
			if st := sim.State(); theirs && (st.URI != theirVideo || st.State != "PLAYING") {
				t.Errorf("theirs was stopped: %s, %q", st.State, st.Actions)
			}
			sim.Close()
		})
	}
}
