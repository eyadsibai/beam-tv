package caster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// A broadcast on TVs of the tests' own, each followed by a goroutine of its own as in the real
// thing, but many times faster. What it does on (simulated) TVs over the network is in the
// contract tests.

// wall is a player and its TVs.
type wall struct {
	*table
	tvs map[string]*couch // by name
	mu  sync.Mutex        // for all that follows, and what's in the TVs
	at  time.Time
	ran []string // of beam, with its stdin
	ok  bool     // what beam answers
	log []string
}

// couch is a TV's player. It plays what it's given, at once.
type couch struct {
	w         *wall
	name      string
	told      []string
	last      handed
	say       looked
	at        float64
	refuse    error
	off       bool
	holds     chan bool // a load waits for this
	late      chan bool // being found does
	stays     bool      // it doesn't start by itself
	appRefuse bool
	faulty    string    // where Beam has a fault: load or look
	slow      chan bool // a seek waits for this
	refuses   error     // the first load, once it has waited
	lg        bool      // it says TRANSITIONING for a look before it plays, as an LG does (#629)
	loading   bool      // and is about to
	looks     int       // it has been looked at so often
	unknown   bool      // it doesn't say where it is
	noSeeks   bool      // it refuses every jump
}

func (c *couch) tell(what string, change func()) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	c.told = append(c.told, what)
	change()
}

func (c *couch) load(v handed) error {
	if c.faulty == "load" {
		panic("a bug")
	}
	err := c.refuse
	c.tell("load", func() { c.last = v })
	if v.app != "" && c.appRefuse {
		return errors.New("no such app")
	}
	if c.holds != nil {
		<-c.holds
	}
	if c.refuses != nil {
		err, c.refuses = c.refuses, nil
	}
	if err == nil && !c.stays {
		c.w.put(func() { c.say, c.at, c.loading = looked{state: "PLAYING"}, v.start, c.lg })
	}
	return err
}
func (c *couch) stop() {
	c.tell("stop", func() { c.say = looked{state: "STOPPED", why: "CANCELLED"} })
}
func (c *couch) stopOurs()          { c.stop() }
func (c *couch) others() bool       { return false }
func (c *couch) pause()             { c.tell("pause", func() { c.say.state = "PAUSED_PLAYBACK" }) }
func (c *couch) play(time.Duration) { c.tell("play", func() { c.say.state = "PLAYING" }) }
func (c *couch) played() toPlay     { return toPlay{} }
func (c *couch) seek(to float64) bool {
	if c.slow != nil {
		<-c.slow
	}
	took := false
	c.tell(fmt.Sprint("seek ", to), func() {
		if took = !c.noSeeks; took {
			c.at = to
		}
	})
	return took
}
func (c *couch) look() (l looked) {
	c.w.put(func() {
		c.looks++
		if c.loading {
			l, c.loading = looked{state: "TRANSITIONING"}, false
			return
		}
		if l = c.say; c.faulty == "look" && l.state == "PLAYING" {
			panic("a bug")
		}
	})
	return l
}
func (c *couch) place() (at float64, known bool, _ float64) {
	c.w.put(func() { at, known = c.at, !c.unknown })
	return at, known, 600
}
func (c *couch) answers(context.Context) bool { return true }
func (c *couch) close()                       {}

func (w *wall) put(change func()) { w.mu.Lock(); defer w.mu.Unlock(); change() }

// newWall has these TVs: "name kind" or "name kind cast".
func newWall(t *testing.T, tvs ...string) (*wall, *py.Object) {
	t.Helper()
	w := &wall{table: newTable(t), tvs: map[string]*couch{}, at: time.Unix(1_800_000_000, 0), ok: true}
	script(t, filepath.Join(w.dir, "bin"), "ffmpeg", `echo "$*" >>'`+w.dir+`/ffmpeg.ran'; echo converted`)
	hosts := map[string]*couch{}
	group := []any{}
	for i, line := range tvs {
		f := strings.Fields(line)
		host, via := fmt.Sprintf("192.0.2.%d", i+1), "dlna"
		if len(f) > 2 {
			via = "chromecast"
		}
		c := &couch{w: w, name: f[0], lg: f[1] == "lg" && via == "dlna"}
		w.tvs[f[0]], hosts[host] = c, c
		group = append(group, py.NewObject().Set("name", f[0]).Set("kind", f[1]).Set("host", host).Set("via", via))
	}
	open := func(ctx context.Context, host string) (screen, error) {
		c := hosts[host]
		if c.late != nil {
			select {
			case <-c.late:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if c.off {
			return nil, errors.New("it didn't answer")
		}
		return c, nil
	}
	w.finder.dlna = func(ctx context.Context, host string, _ int) (screen, error) { return open(ctx, host) }
	w.finder.cast = func(ctx context.Context, host string) (screen, string, error) {
		s, err := open(ctx, host)
		return s, hosts[host].name, err
	}
	w.finder.kind = func(string) string { return "chromecast" }
	w.finder.beam = func(_ context.Context, name, stdin string, _ time.Duration, args ...string) (ok bool) {
		w.put(func() { w.ran = append(w.ran, name+"|"+strings.Join(args, " ")+"|"+stdin); ok = w.ok })
		return ok
	}
	w.queuePlayer.now = func() (at time.Time) { w.put(func() { at = w.at }); return at }
	w.server.now = w.queuePlayer.now
	w.queuePlayer.log = func(_, line string) { w.put(func() { w.log = append(w.log, line) }) }
	// What's posted is done by whoever waits for something: the test
	posts := make(chan func(), 100000)
	w.queuePlayer.post = func(_ string, do func()) { posts <- do }
	w.posted = posts
	return w, py.NewObject().Set("group", group)
}

// go on: time goes by for all of them.
func (w *wall) pass(d time.Duration) { w.put(func() { w.at = w.at.Add(d) }) }

// goesTo has a second go by and these TVs' clocks come to there, at once: a look between the two
// would see a clock move a second early.
func (w *wall) goesTo(at float64, names ...string) {
	w.put(func() {
		for _, name := range names {
			w.tvs[name].at = at
		}
		w.at = w.at.Add(time.Second)
	})
}

// place is where a TV is, as clients are told.
func (w *wall) place(name string) int { at, _ := w.row(name).Get("position").(int); return at }

func (w *wall) until(what string, is func() bool) {
	w.t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		for len(w.posted) > 0 {
			(<-w.posted)()
		}
		w.Poll()
		if is() {
			return
		}
		if time.Now().After(end) {
			w.t.Fatalf("waited 10 s for %s; it's %s", what, py.Dumps(w.Status().State, true))
		}
	}
}

// lookedAt waits until these TVs have been looked at twice more, so that a whole look has seen
// what they say now, however slow the machine (the wall's clock stands meanwhile).
func (w *wall) lookedAt(names ...string) {
	w.t.Helper()
	since := map[string]int{}
	w.put(func() {
		for _, name := range names {
			since[name] = w.tvs[name].looks
		}
	})
	w.until("two more looks at "+strings.Join(names, ", "), func() (done bool) {
		w.put(func() {
			done = !slices.ContainsFunc(names, func(name string) bool { return w.tvs[name].looks < since[name]+2 })
		})
		return done
	})
}

func (w *wall) row(name string) *py.Object {
	for _, x := range listed(w.Status().State.Get("group")) {
		if o := py.AsObject(x); text(o.Get("name")) == name {
			return o
		}
	}
	w.t.Fatal("no row for", name)
	return nil
}

// states waits until the TVs are in these, "name state" each.
func (w *wall) states(want ...string) {
	w.t.Helper()
	w.until(strings.Join(want, ", "), func() bool {
		return !slices.ContainsFunc(want, func(s string) bool {
			name, state, _ := strings.Cut(s, " ")
			return text(w.row(name).Get("state")) != state
		})
	})
}

// told is what a TV has been told since last asked.
func (w *wall) told(name string, want ...string) {
	w.t.Helper()
	var got []string
	w.put(func() { got, w.tvs[name].told = w.tvs[name].told, nil })
	if !slices.Equal(got, want) {
		w.t.Errorf("%s was told %q, not %q", name, got, want)
	}
}

func (w *wall) last(name string) (h handed) { w.put(func() { h = w.tvs[name].last }); return h }

// plays starts it, and has every TV playing.
func (w *wall) plays(to *py.Object, src string) {
	w.t.Helper()
	w.do("play", to, src)
	var want []string
	for name := range w.tvs {
		want = append(want, name+" playing")
	}
	w.states(want...)
	for name := range w.tvs {
		w.put(func() { w.tvs[name].told = nil })
	}
}

func TestEachTVGoesItsOwnWayAndEachFormatIsMadeOnce(t *testing.T) {
	w, to := newWall(t, "a lg", "b dlna", "hub chromecast cast", "ultra chromecast cast")
	// Their names are their models: a Nest Hub plays up to 720p, and so both get that
	w.put(func() { w.tvs["hub"].name = "Nest Hub" })
	to.Set("skipped", []any{py.NewObject().Set("name", "desk").Set("kind", "cec").Set("why", "can't")})
	w.do("play", to, w.film("a.mp4"))
	w.states("a playing", "b playing", "hub playing", "ultra playing", "desk skipped")
	a, b, hub, ultra := w.last("a"), w.last("b"), w.last("hub"), w.last("ultra")
	if a.url != b.url || !strings.Contains(a.url, "/file/") || !a.seekable || a.live || a.title != "a.mp4" {
		t.Error(a, b)
	}
	if hub != ultra || !strings.Contains(hub.url, "/stream/") || hub.mime != "video/mp4" {
		t.Error(hub, ultra)
	}
	if v := w.group.formats[true].video; !strings.Contains(strings.Join(v.convert.Video, " "), "720") {
		t.Error("the Cast devices get", v.convert.Video)
	}
	st := w.Status()
	if st.State.Get("waiting") != false { // it has no queue to wait: a jump is taken, paused too
		t.Errorf("a broadcast says that it waits: %v", st.State.Get("waiting"))
	}
	if text(st.State.Get("leader")) != "a" || st.TV != "a" || text(st.State.Get("state")) != "playing" || len(listed(st.State.Get("group"))) != 5 {
		t.Error(py.Dumps(st.State, true))
	}
	if n := w.group.formats[false].video.length; n != 600 {
		t.Error(n)
	}

	// All are steered together
	w.pass(graceLoad + time.Second)
	w.do("pause", nil)
	w.states("a paused", "b paused", "hub paused", "ultra paused")
	w.do("toggle", nil)
	w.states("a playing", "b playing", "hub playing", "ultra playing")
	for name := range w.tvs {
		w.told(name, "load", "pause", "play")
	}
	w.do("seek", nil, "100")
	w.told("a", "seek 100")
	w.told("b", "seek 100")
	w.told("hub", "load") // a conversion starts over, once
	w.told("ultra", "load")
	if h := w.last("hub"); h != w.last("ultra") || h.url == hub.url || !strings.Contains(h.url, "?t=100&") {
		t.Error(h)
	}
	if err := w.Do("seek", []any{"soon"}, nil); err == nil || err.Error() != "can't read 'soon' as a time" {
		t.Error(err)
	}
	for _, cmd := range []string{"next", "prev", "jump", "remove", "move"} {
		if err := w.Do(cmd, []any{"1", "1"}, nil); err == nil || err.Error() != "a broadcast plays one video; play something on one TV to use the queue" {
			t.Error(cmd, err)
		}
	}
	g := w.group
	w.do("stop", nil)
	w.states("a stopped", "b stopped", "hub stopped", "ultra stopped")
	for name := range w.tvs {
		w.told(name, "stop")
	}
	if len(w.server.sent) != 0 || len(w.server.doors) != 0 || len(w.server.tvs) != 0 {
		t.Error("something can still be fetched")
	}
	if _, err := os.Stat(g.formats[true].video.dir); err == nil {
		t.Error("its folder is still there")
	}
	w.do("pause", nil)
	w.do("seek", nil, "5")
	for name := range w.tvs {
		w.told(name)
	}
	// From where it was, as another broadcast
	w.do("resume", nil)
	w.states("a playing", "b playing")
	if w.group == g || w.group.began != 100 {
		t.Error("it goes on from", w.group.began)
	}
}

func TestOneThatFailsLeavesTheOthers(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna", "c dlna")
	w.tvs["b"].refuse = errors.New("The TV refused\n  the video at http://192.0.2.9/secret")
	w.tvs["c"].off = true
	w.do("play", to, w.film("a private film.mp4"))
	w.states("a playing", "b error", "c error")
	if m := text(w.row("b").Get("message")); m != "The TV refused the video at the link" {
		t.Error(m)
	}
	if st := w.Status().State; text(st.Get("state")) != "playing" || text(st.Get("leader")) != "a" {
		t.Error(py.Dumps(st, true))
	}
	w.put(func() { w.tvs["a"].say = looked{state: "?", gone: true} })
	w.states("a error")
	if st := w.Status().State; text(st.Get("state")) != "error" || text(st.Get("message")) != "No TV could play it: Lost the TV" {
		t.Error(py.Dumps(st, true))
	}
	all := strings.Join(w.log, "\n")
	for _, want := range []string{"broadcast: a (dlna): lost; cast status has why", "broadcast: b (dlna): failed; cast status has why"} {
		if !strings.Contains(all, want) {
			t.Errorf("the log hasn't %q: %s", want, all)
		}
	}
	kept, _ := os.ReadFile(rimokonlog.Path())
	if all += string(kept); strings.Contains(all, "private") || strings.Contains(all, "secret") || !strings.Contains(all, "broadcast: playing (file, on 3 TVs)") {
		t.Error("the log:", all)
	}
	for _, name := range []string{"a", "b", "c"} {
		w.told(name, map[string][]string{"a": {"load"}, "b": {"load"}}[name]...)
	}
}

// A fault in Beam while it deals with one TV leaves the others, and a file that's gone isn't
// named in the log.
func TestAFaultInOneTVsPart(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	crashed := ""
	w.queuePlayer.crash = func(what string, why any, _ []byte) { w.put(func() { crashed = fmt.Sprint(what, ": ", why) }) }
	w.tvs["b"].faulty = "load"
	w.do("play", to, w.film("a.mp4"))
	w.states("a playing", "b error")
	w.put(func() {
		if crashed != "broadcast: a bug" {
			t.Error(crashed)
		}
	})
	if m := text(w.row("b").Get("message")); m != "something went wrong in Rimokon; see: rimokon logs" {
		t.Error(m)
	}
	w.do("play", to, "/films/a secret.mp4")
	w.states("a error", "b error")
	if m := text(w.row("a").Get("message")); m != "file is gone: /films/a secret.mp4" {
		t.Error(m)
	}
	if all := strings.Join(w.log, "\n"); !strings.Contains(all, "broadcast: a (dlna): the file is gone; cast status has why") || strings.Contains(all, "secret") {
		t.Error(all)
	}
}

// One that's still being woken isn't stopped when it comes: it never starts.
// The TV isn't left playing by a fault either, though Beam doesn't know what it's doing.
func TestAFaultStopsTheTV(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	w.queuePlayer.crash = func(string, any, []byte) {}
	w.tvs["b"].faulty = "look"
	w.do("play", to, w.film("a.mp4"))
	w.states("a playing", "b error")
	w.told("b", "load", "stop")
	w.told("a", "load")
}

// What's given up while its TV takes its time doesn't stop what plays there next. The next takes
// its time to get ready too (its look at the file, as on a busy computer: #407), and is waiting
// its turn by the time the first is there.
func TestALateStop(t *testing.T) {
	w, to := newWall(t, "a chromecast cast")
	script(t, filepath.Join(w.dir, "bin"), "ffprobe", `case "$*" in *b.mp4*) sleep 0.3 ;; esac`+"\n"+probed)
	w.pace.command = 20 * time.Millisecond
	a := w.tvs["a"]
	a.holds = make(chan bool)
	w.do("play", to, w.film("a.mp4"))
	loads := func(n int) func() bool {
		return func() (is bool) { w.put(func() { is = len(a.told) == n }); return is }
	}
	w.until("the load", loads(1))
	was := w.group.members[0]
	w.do("play", to, w.film("b.mp4"))
	turn := w.finder.turns.at("192.0.2.1")
	w.until("the next to wait its turn", func() bool { turn.mu.Lock(); defer turn.mu.Unlock(); return turn.now == 2 })
	if !loads(1)() {
		t.Error("the next didn't wait for the first: it may be the first that stays")
	}
	a.holds <- true // the first
	w.until("it to go", func() bool { was.g.mu.Lock(); defer was.g.mu.Unlock(); return was.part.left })
	w.until("the next", func() (is bool) { w.put(func() { is = len(a.told) >= 2 }); return is }) // what, w.told says
	a.holds <- true
	w.states("a playing")
	w.told("a", "load", "load")
	if h := w.last("a"); h.title != "b.mp4" {
		t.Error("it plays", h.title)
	}
	w.do("stop", nil)
	w.told("a", "stop")
}

// One that's stopped while it waits for the one before it isn't sent at all.
func TestStoppingWhileItWaitsItsTurn(t *testing.T) {
	w, to := newWall(t, "a chromecast cast")
	w.pace.command = 20 * time.Millisecond
	a := w.tvs["a"]
	a.holds = make(chan bool)
	w.do("play", to, w.film("a.mp4"))
	w.until("the load", func() (is bool) { w.put(func() { is = len(a.told) == 1 }); return is })
	w.do("play", to, w.film("b.mp4"))
	next := w.group.members[0]
	w.until("its turn to come", func() bool { next.g.mu.Lock(); defer next.g.mu.Unlock(); return next.part.handed })
	w.do("stop", nil)
	w.until("it to go", func() bool { next.g.mu.Lock(); defer next.g.mu.Unlock(); return next.part.left })
	w.told("a", "load", "stop")
	a.holds <- true // the first is there only now, and so is its stop
	w.until("its stop", func() (is bool) { w.put(func() { is = len(a.told) == 1 }); return is })
	w.told("a", "stop")
	if h := w.last("a"); h.title != "a.mp4" {
		t.Error("it was sent", h.title)
	}

	// The queue waits before it gets to the service's goroutine, so that can be stopped too
	turn := w.finder.turns.at("192.0.2.1")
	turn.loading <- struct{}{}
	w.do("play", cast(on("192.0.2.1")), w.film("c.mp4"))
	w.until("it to be ready", func() bool { return w.attempt != nil && w.tv.screen != nil })
	began := time.Now()
	w.do("stop", nil)
	if took := time.Since(began); took > time.Second {
		t.Error("it took", took)
	}
	<-turn.loading
}

// When nothing newer plays after all, a late stop is sent: the TV may have the old video.
func TestALateStopWithNothingNewer(t *testing.T) {
	all := turns{wait: 10 * time.Millisecond}
	for _, refused := range []bool{false, true} {
		old, next := &stage{t: &table{}}, &stage{t: &table{}}
		a, b := all.screen("tv", old), all.screen("tv", next)
		a.load(handed{})
		if refused {
			next.refuse = errors.New("no")
		}
		b.load(handed{})
		if !refused {
			a.stop()
			b.stop()
		}
		old.told = nil
		if a.stop(); !slices.Equal(old.told, []string{"stop"}) {
			t.Error(refused, old.told)
		}
	}
	// Also when it was held back because the next one was still to come, which then isn't taken
	old, next := &stage{t: &table{}}, &stage{t: &table{}}
	a1, b1 := all.screen("third", old), all.screen("third", next).(*inTurn)
	a1.load(handed{})
	b1.wait = time.Minute
	next.refuse = errors.New("no")
	b1.turn.loading <- struct{}{}
	tried := make(chan error)
	go func() { tried <- b1.load(handed{}) }()
	for now := 0; now != 2; time.Sleep(time.Millisecond) {
		b1.turn.mu.Lock()
		now = b1.turn.now
		b1.turn.mu.Unlock()
	}
	a1.stop()
	<-b1.turn.loading
	if err := <-tried; err != next.refuse || !slices.Equal(old.told, []string{"load"}) || !slices.Equal(next.told, []string{"load", "stop"}) {
		t.Error(err, old.told, next.told)
	}
	next.told = nil
	if b1.load(handed{}); !slices.Equal(next.told, []string{"load"}) {
		t.Error("it was stopped for that one again:", next.told)
	}

	// Nor when the next one is given up on before it's sent: the old one's stop goes, held back or not
	for _, early := range []bool{false, true} {
		old, next := &stage{t: &table{}}, &stage{t: &table{}}
		host := fmt.Sprint("given up ", early)
		a, b := all.screen(host, old), all.screen(host, next).(*inTurn)
		a.load(handed{})
		ctx, cancel := context.WithCancel(context.Background())
		b.wait = time.Minute
		b.turn.loading <- struct{}{}
		tried := make(chan error)
		go func() { tried <- b.load(handed{until: ctx}) }()
		for now := 0; now != 2; time.Sleep(time.Millisecond) {
			b.turn.mu.Lock()
			now = b.turn.now
			b.turn.mu.Unlock()
		}
		if early { // held back, as the next one was to come
			a.stop()
		}
		cancel()
		if err := <-tried; err != context.Canceled {
			t.Error(err)
		}
		<-b.turn.loading
		if !early {
			a.stop()
		}
		if !slices.Equal(old.told, []string{"load", "stop"}) && !slices.Equal(next.told, []string{"stop"}) {
			t.Error(early, "the old one plays on:", old.told, next.told)
		}
		if slices.Contains(next.told, "load") {
			t.Error("it was sent:", next.told)
		}
	}

	// A screen whose new video isn't taken stops its own, which the TV still has; another's it leaves
	own := &stage{t: &table{}}
	c := all.screen("fourth", own)
	c.load(handed{})
	own.refuse = errors.New("no")
	if c.load(handed{}); !slices.Equal(own.told, []string{"load", "load", "stop"}) {
		t.Error(own.told)
	}
	own.told, own.refuse = nil, nil
	theirs := &stage{t: &table{}}
	c.load(handed{})
	all.screen("fourth", theirs).load(handed{})
	own.refuse = errors.New("no")
	if c.load(handed{}); !slices.Equal(own.told, []string{"load", "load"}) {
		t.Error("it stopped another's video:", own.told)
	}

	// A slow TV's second stop is owed too, when it's held back for a video that isn't then taken
	slow, newer := &stage{t: &table{}}, &stage{t: &table{}}
	e, f := all.screen("fifth", slow).(*inTurn), all.screen("fifth", newer)
	e.load(handed{})
	newer.refuse = errors.New("no")
	done := make(chan error)
	e.unlessOver(func() { // the TV holds Play: the video is stopped, and the next one claims the TV
		e.stop()
		e.turn.loading <- struct{}{}
		go func() { done <- f.load(handed{}) }()
		for now := 0; now != 2; time.Sleep(time.Millisecond) {
			e.turn.mu.Lock()
			now = e.turn.now
			e.turn.mu.Unlock()
		}
	}, func() { slow.tell("second stop") })
	<-e.turn.loading
	if err := <-done; err != newer.refuse || !slices.Equal(slow.told, []string{"load", "stop"}) || !slices.Equal(newer.told, []string{"load", "stop"}) {
		t.Error(err, slow.told, newer.told)
	}

	// A video doesn't wait for ever for the one before it, and one that was replaced isn't sent
	s, won := &stage{t: &table{}}, &stage{t: &table{}}
	a, b := all.screen("other", s).(*inTurn), all.screen("other", won)
	a.turn.loading <- struct{}{}
	if err := b.load(handed{}); err != nil {
		t.Error(err)
	}
	a.wait = 10 * time.Second
	said, bSaid := make(chan error), make(chan error)
	go func() { said <- a.load(handed{}) }()
	for mine := 0; mine != 2; time.Sleep(time.Millisecond) {
		a.turn.mu.Lock()
		mine = a.mine
		a.turn.mu.Unlock()
	}
	b.(*inTurn).wait = time.Minute
	go func() { bSaid <- b.load(handed{}) }()
	for now := 0; now != 3; time.Sleep(time.Millisecond) {
		a.turn.mu.Lock()
		now = a.turn.now
		a.turn.mu.Unlock()
	}
	<-a.turn.loading
	if lost, played := <-said, <-bSaid; lost != errReplaced || played != nil || len(s.told) != 0 ||
		!slices.Equal(won.told, []string{"load", "load"}) {
		t.Error(lost, played, s.told, won.told)
	}
}

// A TV whose own player was slow to open is stopped once it has.
func TestAPlayThatWasStopped(t *testing.T) {
	var all turns
	a, b := all.screen("tv", &stage{t: &table{}}).(*inTurn), all.screen("tv", &stage{t: &table{}}).(*inTurn)
	said := ""
	play := func(s *inTurn, during func()) string {
		said = ""
		s.unlessOver(func() { said += "play "; during() }, func() { said += "stop" })
		return said
	}
	a.load(handed{})
	for _, c := range []struct {
		during func()
		want   string
	}{{func() {}, "play "}, {a.stop, "play stop"}, {func() {}, ""}} {
		if got := play(a, c.during); got != c.want {
			t.Errorf("%q, not %q", got, c.want)
		}
	}
	// Unless it has been handed something else
	a.load(handed{})
	if got := play(a, func() { a.stop(); a.load(handed{}) }); got != "play " {
		t.Error(got)
	}
	if got := play(a, func() { a.stop(); b.load(handed{}) }); got != "play " {
		t.Error(got)
	}
	was, now := a.screen.(*stage), b.screen.(*stage)
	was.told, now.told = nil, nil
	a.stop() // it's b's now
	b.stop()
	if len(was.told) != 0 || !slices.Equal(now.told, []string{"stop"}) {
		t.Error(was.told, now.told)
	}
}

// When every TV is done, nothing is kept for them.
func TestWhatItHoldsWhenAllAreDone(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	w.plays(to, w.film("old.mp4"))
	dir := w.group.formats[false].video.dir
	w.pass(graceLoad + time.Second)
	w.put(func() { w.tvs["a"].say = looked{state: "STOPPED"} })
	w.states("a stopped", "b playing")
	if _, err := os.Stat(dir); err != nil || len(w.server.sent) != 1 {
		t.Error("b's is gone:", err, w.server.sent)
	}
	w.put(func() { w.tvs["b"].say = looked{state: "STOPPED"} })
	w.until("nothing to be left", func() bool {
		_, err := os.Stat(dir)
		return err != nil && len(w.server.sent) == 0 && len(w.server.doors) == 0
	})
	w.states("a stopped", "b stopped")
	w.do("resume", nil)
	w.states("a playing", "b playing")
}

func TestStoppingWhileOneIsGettingReady(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	w.tvs["b"].late = make(chan bool)
	w.do("play", to, w.film("a.mp4"))
	w.states("a playing", "b connecting")
	began := time.Now()
	w.do("stop", nil)
	if took := time.Since(began); took > time.Second {
		t.Error("it took", took)
	}
	w.states("a stopped", "b stopped")
	w.told("a", "load", "stop")
	w.told("b")
}

// One that's being handed the video can't be stopped until it has it: then it is.
func TestStoppingWhileOneIsHandedTheVideo(t *testing.T) {
	for _, app := range []bool{false, true} {
		w, to := newWall(t, "a chromecast cast")
		w.pace.command = 50 * time.Millisecond
		a := w.tvs["a"]
		a.holds = make(chan bool)
		src := w.film("a.mp4")
		if app {
			src = "https://youtu.be/dQw4w9WgXcQ"
		}
		w.do("play", to, src)
		w.until("the load", func() (is bool) { w.put(func() { is = len(a.told) > 0 }); return is })
		w.do("stop", nil)
		w.states("a stopped") // as far as anybody who asks can tell
		w.told("a", "load")
		close(a.holds)
		g := w.group
		w.until("it to go", func() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.members[0].part.left })
		w.told("a", "stop")
	}
}

// One that waits, as the broadcast is paused, has nothing to stop: it may be on something else.
func TestStoppingWhileOneWaits(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	w.tvs["b"].late = make(chan bool)
	w.do("play", to, w.film("a.mp4"))
	w.states("a playing", "b connecting")
	w.do("pause", nil)
	w.tvs["b"].late <- true
	w.until("it to wait", func() bool { return text(w.row("b").Get("message")) == "Waiting: the broadcast is paused" })
	w.do("stop", nil)
	w.states("a stopped", "b stopped")
	w.told("b")
}

func TestPausingWhileOneIsGettingReady(t *testing.T) {
	for _, film := range []string{"a.mp4", "old.mp4"} {
		w, to := newWall(t, "a dlna", "b dlna", "c dlna")
		b, c := w.tvs["b"], w.tvs["c"]
		b.late, c.stays = make(chan bool), true
		w.do("play", to, w.film(film))
		w.states("a playing", "b connecting", "c starting")
		w.do("pause", nil)
		w.states("a paused", "b connecting", "c starting")
		b.late <- true
		w.until("it to wait", func() bool { return text(w.row("b").Get("message")) == "Waiting: the broadcast is paused" })
		w.told("b")
		// One that was starting is paused as it begins
		w.put(func() { c.say = looked{state: "PLAYING"} })
		w.states("c paused")
		w.told("c", "load", "pause")
		shared := w.last("a").url

		// The leader is further on by the time the others go on: b joins it there
		w.pass(graceLoad + time.Second)
		w.put(func() { w.tvs["a"].at = 200 })
		w.until("its position", func() bool { return w.place("a") == 200 })
		w.do("resume", nil)
		w.states("a playing", "b playing", "c playing")
		if film == "a.mp4" {
			w.told("b", "load", "seek 200")
			if w.last("b").url != shared {
				t.Error("a file has another address")
			}
		} else {
			w.told("b", "load")
			if h := w.last("b"); h.url == shared || !strings.Contains(h.url, "?t=200&") {
				t.Error("it joined at", h.url)
			}
		}
		if !strings.Contains(strings.Join(w.log, "\n"), "broadcast: b joins late, at 3:20, where a is") {
			t.Error(w.log)
		}

		// A jump: its own conversion ends, and it's with the others again
		own := w.group.members[1].own
		w.do("seek", nil, "+50")
		w.states("a playing", "b playing")
		if film == "old.mp4" && (w.last("b").url != w.last("a").url || w.server.find(own.token) != nil) {
			t.Error("it still has its own:", w.last("b").url)
		}
	}
}

// Several jumps while a TV is being handed the video: it's handed the newest, once.
func TestJumpingWhileOneIsHandedTheVideo(t *testing.T) {
	for _, film := range []string{"a.mp4", "old.mp4"} {
		for _, via := range []string{"", " cast"} {
			w, to := newWall(t, "a dlna"+via)
			w.pace.command = 20 * time.Millisecond
			a := w.tvs["a"]
			a.holds = make(chan bool, 9)
			w.do("play", to, w.film(film))
			w.until("the load", func() (is bool) { w.put(func() { is = len(a.told) > 0 }); return is })
			w.do("seek", nil, "100")
			w.do("seek", nil, "300")
			a.holds <- true
			a.holds <- true
			w.states("a playing")
			switch h := w.last("a"); {
			case film == "old.mp4":
				w.told("a", "load", "load")
				if !strings.Contains(h.url, "?t=300&") {
					t.Error(h.url)
				}
			case via != "":
				w.told("a", "load", "load")
				if h.start != 300 {
					t.Error(h.start)
				}
			default:
				w.told("a", "load", "seek 300")
			}
			if at := w.place("a"); at != 300 {
				t.Error("it's at", at)
			}
		}
	}
}

// A device that finds the old conversion gone, as it was jumped in, is handed the new one.
func TestAJumpWhileADeviceFetches(t *testing.T) {
	w, to := newWall(t, "a chromecast cast")
	w.pace.command = 20 * time.Millisecond
	a := w.tvs["a"]
	a.holds, a.refuses = make(chan bool, 9), errors.New("it couldn't fetch it")
	w.do("play", to, w.film("old.mp4"))
	w.until("the load", func() (is bool) { w.put(func() { is = len(a.told) > 0 }); return is })
	w.do("seek", nil, "100")
	a.holds <- true
	a.holds <- true
	w.states("a playing")
	w.told("a", "load", "load")
	if h := w.last("a"); !strings.Contains(h.url, "?t=100&") {
		t.Error(h.url)
	}

	// Or it says so later
	g := w.newBroadcast(w.newItem(w.film("old.mp4"), to), to, true)
	defer g.cancel()
	m := g.members[0]
	m.tv.screen, m.state, m.order.jump = a, "starting", true
	m.heard.deadline = w.at.Add(time.Hour)
	w.put(func() { a.say = looked{state: "STOPPED", why: "ERROR"} })
	if m.look(); m.state != "starting" {
		t.Error(m.state, m.message)
	}
	m.order.jump = false
	if m.look(); m.state != "error" {
		t.Error(m.state)
	}
}

// One that's ready while the leader is on its way elsewhere starts there, not where it was.
func TestJoiningDuringAJump(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	a, b := w.tvs["a"], w.tvs["b"]
	b.late, a.slow = make(chan bool), make(chan bool, 2)
	t.Cleanup(func() { close(a.slow) })
	w.do("play", to, w.film("a.mp4"))
	w.states("a playing", "b connecting")
	w.pass(graceLoad + time.Second)
	w.put(func() { a.at = 500 })
	w.until("its place", func() bool { return w.place("a") == 500 })
	w.pace.command = 20 * time.Millisecond
	w.group.pace.command = w.pace.command
	w.do("seek", nil, "0")
	b.late <- true
	w.states("b playing")
	w.do("seek", nil, "+40") // from where it's going
	for range 2 {
		a.slow <- true
	}
	w.until("their places", func() bool { return w.place("a") == 40 && w.place("b") == 40 })
	w.told("a", "load", "seek 0", "seek 40")
	w.told("b", "load", "seek 40")
}

// What's done while the leader is on its way to another place goes by that place.
func TestCommandsDuringTheLeadersJump(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	a := w.tvs["a"]
	w.plays(to, w.film("a.mp4"))
	w.pass(graceLoad + time.Second)
	w.put(func() { a.at = 500 })
	w.until("its place", func() bool { return w.place("a") == 500 })
	w.group.pace.command = 20 * time.Millisecond
	a.slow = make(chan bool, 2)
	t.Cleanup(func() { close(a.slow) })
	w.do("seek", nil, "100")
	w.do("seek", nil, "200")
	w.do("resync", nil)
	a.slow <- true
	a.slow <- true
	w.until("their places", func() bool { return w.place("a") == 200 && w.place("b") == 200 })
	w.do("seek", nil, "300")
	src := w.group.item.Src
	w.do("stop", nil)
	if at := w.positions.Saved(src); at != 300 {
		t.Error("it goes on from", at)
	}
}

// A TV that was paused from its own remote stays so when all are taken elsewhere.
func TestAJumpAfterTheRemote(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	w.plays(to, w.film("a.mp4"))
	w.pass(graceLoad + time.Second)
	w.put(func() { w.tvs["b"].say.state = "PAUSED_PLAYBACK" })
	w.states("a playing", "b paused")
	w.do("seek", nil, "30")
	w.told("a", "seek 30")
	w.told("b", "seek 30")
	w.do("resume", nil)
	w.states("b playing")
}

// The service that ends doesn't wait long for a slow TV: what replaces it wouldn't either.
func TestTheEndWithASlowTV(t *testing.T) {
	w, to := newWall(t, "a chromecast cast")
	w.pace.command = time.Minute
	a := w.tvs["a"]
	a.holds = make(chan bool)
	w.do("play", to, w.film("old.mp4"))
	w.until("the load", func() (is bool) { w.put(func() { is = len(a.told) > 0 }); return is })
	dir, began := w.group.formats[true].video.dir, time.Now()
	w.End()
	if took := time.Since(began); took > 2*endWait {
		t.Error("it took", took)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("its folder is still there")
	}
	close(a.holds)
}

func TestResync(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	if err := w.Do("resync", nil, nil); err == nil || !strings.HasPrefix(err.Error(), "nothing is being broadcast") {
		t.Error(err)
	}
	w.tvs["a"].stays, w.tvs["b"].stays = true, true
	w.do("play", to, w.film("a.mp4"))
	w.states("a starting", "b starting")
	if err := w.Do("resync", nil, nil); err == nil || err.Error() != "no TV in the broadcast is playing yet" {
		t.Error(err)
	}
	w.put(func() { w.tvs["a"].say.state, w.tvs["b"].say.state = "PLAYING", "PLAYING" })
	w.states("a playing", "b playing")
	w.pass(graceLoad + time.Second)
	w.put(func() { w.tvs["a"].at, w.tvs["b"].at = 120, 118 })
	w.until("their places", func() bool { return w.place("a") == 120 })
	w.told("a", "load")
	w.told("b", "load")
	w.do("resync", nil)
	w.told("a")
	w.told("b", "seek 120")

	// A converted one starts over for all
	w.tvs["a"].stays, w.tvs["b"].stays = false, false
	w.plays(to, w.film("old.mp4"))
	w.pass(graceLoad + time.Second)
	w.put(func() { w.tvs["a"].at = 60 })
	w.until("its place", func() bool { return w.place("a") == 60 })
	w.do("resync", nil)
	w.told("a", "load")
	w.told("b", "load")
}

func TestHowItEndsOnEachTV(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna", "c chromecast cast")
	film := w.film("a.mp4")
	w.plays(to, film)
	w.pass(graceLoad + time.Second)
	w.put(func() {
		w.tvs["a"].at, w.tvs["b"].at = 590, 300
	})
	w.until("their places", func() bool {
		return w.place("a") == 590 && w.place("b") == 300
	})
	// Stopped from its remote: the others go on, and it's left alone from then on
	w.put(func() { w.tvs["b"].say = looked{state: "STOPPED"} })
	w.states("a playing", "b stopped", "c playing")
	if m := text(w.row("b").Get("message")); m != "Stopped on the TV" {
		t.Error(m)
	}
	// At its end; then the next one leads, until it ends too
	w.put(func() { w.tvs["a"].say = looked{state: "STOPPED"} })
	w.states("a finished", "c playing")
	if l := text(w.Status().State.Get("leader")); l != "c" {
		t.Error(l, "leads")
	}
	w.put(func() { w.tvs["c"].say = looked{state: "STOPPED", why: "FINISHED"} })
	w.states("c finished")
	w.until("the end", func() bool { return text(w.Status().State.Get("message")) == "Finished" })
	w.until("it to be watched", func() bool { p, _ := w.positions.store().Get(film); return p.Watched })
	w.do("stop", nil)
	for name := range w.tvs {
		w.told(name)
	}
}

func TestTheEndOfAConversion(t *testing.T) {
	for _, c := range []struct{ name, ffmpeg, state, message string }{
		{"all of it", "echo converted", "finished", ""},
		{"cut short", "echo part; exit 1", "error", "The conversion stopped partway through"},
		{"still going", "echo part; exec sleep 30", "stopped", "Stopped on the TV"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, to := newWall(t, "a dlna")
			script(t, filepath.Join(w.dir, "bin"), "ffmpeg", c.ffmpeg)
			w.finder.stands = func(context.Context, string) []string { return []string{"192.0.2.1", "127.0.0.1"} }
			film := w.film("old.mp4")
			w.plays(to, film)
			w.pass(graceLoad + time.Second)
			w.put(func() { w.tvs["a"].at = 100 })
			w.until("its place", func() bool { return w.positions.Saved(film) == 100 || w.place("a") == 100 })
			w.pass(saveEvery + time.Second)
			w.until("it to be kept", func() bool { return w.positions.Saved(film) == 100 })
			ctx, hangUp := context.WithCancel(context.Background())
			defer hangUp()
			req, _ := http.NewRequestWithContext(ctx, "GET", w.last("a").url, nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if c.state != "stopped" {
				io.Copy(io.Discard, resp.Body)
			}
			resp.Body.Close()
			w.put(func() { w.tvs["a"].say = looked{state: "STOPPED"} })
			w.states("a " + c.state)
			if m := text(w.row("a").Get("message")); m != c.message {
				t.Error(m)
			}
			w.Poll()
			if p, ok := w.positions.store().Get(film); !ok || p.Watched != (c.state == "finished") {
				t.Error("its place:", p, ok)
			}
		})
	}
}

func TestYouTubeInEachTVsOwnApp(t *testing.T) {
	const link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	w, to := newWall(t, "lg lg", "sam samsung", "cc chromecast cast", "old dlna")
	looks := 0
	w.prep.visit = func(_ context.Context, link string) *Page {
		w.put(func() { looks++ })
		return nowhere(nil, link)
	}
	w.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
		w.put(func() { looks++ })
		return &Link{Title: "A song", Info: Info{Streams: []Stream{}}}, nil
	}
	w.do("play", to, link)
	w.states("lg playing", "sam playing", "cc playing", "old playing")
	if looks != 2 {
		t.Error("looked up", looks)
	}
	w.told("lg")
	if h := w.last("cc"); h.app != "dQw4w9WgXcQ" || h.url != "" {
		t.Error(h)
	}
	if st := w.Status().State; text(st.Get("leader")) != "cc" || text(w.row("lg").Get("mode")) != "tvapp" || text(st.Get("title")) != "A song" {
		t.Error(py.Dumps(st, true))
	}
	w.do("pause", nil)
	w.do("resume", nil)
	w.do("seek", nil, "40")
	w.do("stop", nil)
	w.told("cc", "load", "pause", "play", "seek 40", "stop")
	w.put(func() { slices.Sort(w.ran) })
	want := []string{"lg|tv pause|", "lg|tv play|", "lg|tv stop|", "lg|tv youtube --stdin|" + link + "\n",
		"sam|tv pause|", "sam|tv play|", "sam|tv stop|", "sam|tv youtube --stdin|" + link + "\n"}
	if !slices.Equal(w.ran, want) {
		t.Errorf("%q", w.ran)
	}

	// Their apps don't take it: it's cast to them, from one look at the link
	w.ok, w.tvs["cc"].appRefuse, looks = false, true, 0
	w.do("play", to, link)
	w.states("lg playing", "sam playing", "cc playing", "old playing")
	if h := w.last("lg"); h.url == "" || h != w.last("old") || w.last("cc").url == "" || looks != 2 {
		t.Error(h, w.last("cc"), looks)
	}
}

// A Cast device's YouTube app fetches the video from the internet: when it never plays there, this
// computer's firewall isn't suggested, as it is for a TV that was to fetch it from here.
func TestABroadcastThatACastDevicesYouTubeAppNeverPlays(t *testing.T) {
	w, to := newWall(t, "cc chromecast cast", "old dlna")
	w.prep.visit = nowhere
	w.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
		return &Link{Title: "A song", Info: Info{Streams: []Stream{}}}, nil
	}
	for _, c := range w.tvs {
		c.stays, c.say = true, looked{state: "TRANSITIONING"}
	}
	w.do("play", to, "https://www.youtube.com/watch?v=dQw4w9WgXcQ")
	w.states("cc starting", "old starting")
	if cc, old := w.last("cc"), w.last("old"); cc.app != "dQw4w9WgXcQ" || cc.url != "" || !strings.Contains(old.url, "/stream/") {
		t.Fatalf("they were given %+v and %+v", cc, old)
	}
	w.pass(startWait + time.Second)
	w.states("cc error", "old error")
	const why = "The TV didn't start playing"
	if m := text(w.row("cc").Get("message")); m != why {
		t.Errorf("cc: %s", m)
	}
	if m := text(w.row("old").Get("message")); m != why+". If it never fetched the video, run: rimokon firewall" {
		t.Errorf("old: %s", m)
	}
}

// From the start means it, even when it doesn't get to play.
func TestARestartForgetsWhereItWas(t *testing.T) {
	w, to := newWall(t, "a dlna")
	film := w.film("a.mp4")
	w.plays(to, film)
	w.pass(graceLoad + time.Second)
	w.put(func() { w.tvs["a"].at = 100 })
	w.until("its place", func() bool { return w.place("a") == 100 })
	w.put(func() { w.tvs["a"].refuse = errors.New("no") })
	w.do("restart", nil)
	w.states("a error")
	if w.positions.Has(film) {
		t.Error("it would go on from", w.positions.Saved(film))
	}
}

// A TV that refuses a jump stays where it is, is believed as before, and is named; the others are taken
// there (#782).
func TestABroadcastJumpATVRefuses(t *testing.T) {
	w, to := newWall(t, "a lg", "b sony", "c lg")
	w.plays(to, w.film("a.mp4"))
	w.states("a playing", "b playing", "c playing")
	w.pass(graceLoad + time.Second)
	w.goesTo(50, "a", "b", "c")
	w.lookedAt("a", "b", "c")
	w.put(func() { w.tvs["b"].noSeeks = true })
	refused := func(cmd, want string, args ...any) {
		t.Helper()
		var no refusal
		if err := w.Do(cmd, args, nil); !errors.As(err, &no) || string(no) != want {
			t.Errorf("%s: %v", cmd, err)
		}
	}
	refused("seek", "b didn't take the jump", "100")
	if at := []int{w.place("a"), w.place("b"), w.place("c")}; !slices.Equal(at, []int{100, 50, 100}) {
		t.Error("they're at", at)
	}
	w.put(func() { w.tvs["b"].say.state = "PAUSED_PLAYBACK" })
	w.lookedAt("b")
	w.states("a playing", "b paused", "c playing")
	refused("resync", "b didn't take the jump")
	w.put(func() { w.tvs["a"].noSeeks = true })
	refused("seek", "a, b didn't take the jump", "200")
	w.put(func() { w.tvs["a"].noSeeks, w.tvs["b"].noSeeks = false, false })
	w.do("seek", nil, "300")
}

// A live stream can't be jumped in: it starts over where it is now, which the TVs count from 0.
func TestAJumpInALiveStream(t *testing.T) {
	w, to := newWall(t, "a dlna", "b chromecast cast")
	w.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
		return &Link{Title: "Live", Live: true, Info: Info{Streams: []Stream{}}}, nil
	}
	w.plays(to, "https://example.com/live.m3u8")
	w.do("seek", nil, "100")
	w.until("it to start over", func() (is bool) {
		w.put(func() { is = slices.Contains(w.tvs["a"].told, "load") && slices.Contains(w.tvs["b"].told, "load") })
		return is
	})
	w.states("a playing", "b playing")
	for _, name := range []string{"a", "b"} {
		if h := w.last(name); !h.live || !strings.Contains(h.url, "?t=0&") {
			t.Error(name, h)
		}
	}
	w.pass(graceLoad + time.Second)
	w.put(func() { w.tvs["a"].at, w.tvs["b"].at = 7, 7 })
	w.until("their places", func() bool { return w.place("a") == 7 && w.place("b") == 7 })
}

// The queue is left as it was, and what plays on one TV takes over from a broadcast.
func TestABroadcastAndTheQueue(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	w.finder.stands = func(_ context.Context, host string) []string { return []string{host} }
	one := py.NewObject().Set("host", "192.0.2.1").Set("tv", "a")
	a, b := w.film("a.mp4"), w.film("b.mp4")
	w.do("play", one, a, b)
	w.settle()
	w.after(time.Second)
	w.is("playing", "")
	w.pass(graceLoad + time.Second)
	w.put(func() { w.tvs["a"].at = 100 })
	w.after(time.Second)
	w.plays(to, w.film("c.mp4"))
	if w.positions.Saved(a) != 100 || len(w.items) != 2 || w.state != "stopped" {
		t.Error(w.positions.Saved(a), w.items, w.state)
	}
	w.do("clear", nil)
	w.told("b", "stop")
	if w.group != nil || len(w.items) != 0 || text(w.Status().State.Get("state")) != "idle" {
		t.Error("it's still", py.Dumps(w.Status().State, true))
	}
	w.plays(to, w.film("c.mp4"))
	w.do("play", one, b)
	w.settle()
	w.told("b", "stop")
	w.told("a", "stop", "load")
	if w.Status().State.Has("group") {
		t.Error("it's still a broadcast")
	}
	for _, c := range []struct {
		args []any
		opts *py.Object
		why  string
	}{
		{[]any{a, b}, to, "a broadcast plays one video at a time"},
		{[]any{"library:tv/1"}, to, "a broadcast plays files and links; play a library item on one TV"},
		{[]any{a}, py.NewObject().Set("group", []any{py.NewObject().Set("name", "x")}), "none of those TVs can take a video"},
	} {
		if err := w.Do("play", c.args, c.opts); err == nil || err.Error() != c.why || w.group != nil {
			t.Error(err)
		}
	}
}

// ---------- one conversion for several TVs ----------

func sharingOf(t *testing.T, ffmpeg string, expect ...string) (*sharing, func() []string) {
	t.Helper()
	// The stand-in's tools wherever they are (a Nix build has no /usr/bin), and no other ffmpeg:
	// looked for before PATH has only the stand-in
	var path []string
	for _, tool := range []string{"head", "sleep"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skip("needs", tool)
		}
		path = append(path, filepath.Dir(p))
	}
	dir, ran := tools(t, map[string]string{"ffmpeg": ffmpeg})
	t.Setenv("PATH", strings.Join(append([]string{dir, filepath.Dir(bash)}, path...), ":"))
	var tvs [][]string
	for _, e := range expect {
		tvs = append(tvs, strings.Split(e, ","))
	}
	s := share(conversion(false), nil, 90, tvs, func(string, string) {})
	s.tick = 5 * time.Millisecond
	t.Cleanup(s.kill)
	return s, ran
}

// taking reads a share of the stream, and counts it.
func taking(s *sharing, from string) (done chan int) {
	done = make(chan int, 1)
	r := s.attach(from, func() {})
	if r == nil {
		return nil
	}
	go func() {
		var b strings.Builder
		s.read(context.Background(), r, &b)
		done <- b.Len()
	}()
	return done
}

func (s *sharing) is(what func() bool) bool { s.mu.Lock(); defer s.mu.Unlock(); return what() }

func soon(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited 20 s for", what)
		}
	}
}

func TestOneConversionForSeveralTVs(t *testing.T) {
	s, ran := sharingOf(t, "head -c 6000000 /dev/zero", "a", "b")
	a, b := taking(s, "a"), taking(s, "b")
	if x, y := <-a, <-b; x != 6000000 || y != 6000000 {
		t.Error(x, y)
	}
	if got := ran(); len(got) != 1 || !strings.Contains(got[0], "-ss 90.0 ") {
		t.Error(got)
	}
	if broke, all := s.end([]string{"b"}); broke || !all {
		t.Error(broke, all)
	}
	if _, all := s.end([]string{"c"}); all {
		t.Error("one that never came has had it all")
	}
	if n := <-taking(s, "a"); n != 6000000 { // some fetch the start twice
		t.Error("the second time:", n)
	}
}

// A slow TV can drain the first part then stop taking data while the
// producer is still running. This models the reader being descheduled.
type pausedSharedReader struct {
	n      int
	resume <-chan struct{}
}

func (w *pausedSharedReader) Write(p []byte) (int, error) {
	if w.n >= 3000000 {
		<-w.resume
	}
	w.n += len(p)
	return len(p), nil
}

// Its start goes once every TV has it and some time has passed, and ones that come then are told.
func TestTheStartOfASharedConversion(t *testing.T) {
	dir := t.TempDir()
	go1, go2 := filepath.Join(dir, "go1"), filepath.Join(dir, "go2")
	s, _ := sharingOf(t, "head -c 3000000 /dev/zero; while [ ! -e '"+go1+"' ]; do sleep 0.01; done; head -c 5000000 /dev/zero; while [ ! -e '"+go2+"' ]; do sleep 0.01; done; head -c 2000000 /dev/zero", "a", "::ffff:b,b")
	s.join = 0
	resume := make(chan struct{})
	resumeReader := sync.OnceFunc(func() { close(resume) })
	defer resumeReader()
	w := &pausedSharedReader{resume: resume}
	a := make(chan int, 1)
	r := s.attach("a", func() {})
	go func() { s.read(context.Background(), r, w); a <- w.n }()
	soon(t, "the first part", func() bool {
		return s.is(func() bool { return len(s.readers) == 1 && s.readers[0].pos == 3000000 })
	})
	if s.is(func() bool { return s.base != 0 }) {
		t.Error("the start went at once")
	}
	if err := os.WriteFile(go1, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// No trimming occurs until a producer write after the reader has
	// advanced by sharedStep. Hold the producer at this real checkpoint
	// even on a busy machine where it outruns the reader.
	soon(t, "producer reaches the second part", func() bool { return s.is(func() bool { return s.base+len(s.buf) == 8000000 }) })
	resumeReader()
	soon(t, "reader has crossed the retained step", func() bool { return s.is(func() bool { return r.pos == 8000000 }) })
	if err := os.WriteFile(go2, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if n := <-a; n != 10000000 {
		t.Error(n)
	}
	if s.is(func() bool { return s.base == 0 }) || s.attach("b", func() {}) != nil {
		t.Error("the start is still there")
	}

	// Kept while one that's expected hasn't come
	s, _ = sharingOf(t, "head -c 10000000 /dev/zero", "a", "b")
	s.join = 5 * time.Second
	s.started = time.Time{}
	if n := <-taking(s, "a"); n != 10000000 {
		t.Error(n)
	}
	if n := <-taking(s, "b"); n != 10000000 {
		t.Error("the second got", n)
	}
	// But not without end
	s, _ = sharingOf(t, "head -c 10000000 /dev/zero", "a", "b")
	s.join, s.window = time.Minute, 1<<20
	if n := <-taking(s, "a"); n != 10000000 || s.is(func() bool { return s.base == 0 }) {
		t.Error(n, "and all of it is held")
	}
}

func TestATVThatStopsReading(t *testing.T) {
	s, _ := sharingOf(t, "head -c 8000000 /dev/zero", "a", "b")
	s.join, s.window, s.stuck = 0, 1<<20, 300*time.Millisecond
	kicked := make(chan bool, 1)
	s.attach("b", func() { kicked <- true })
	s.pause(true)
	a := taking(s, "a")
	select { // none is stuck while it's paused
	case <-kicked:
		t.Error("let go while paused")
	case n := <-a:
		t.Fatal("all of it went past one that hasn't read:", n)
	case <-time.After(900 * time.Millisecond):
	}
	s.pause(false)
	select {
	case n := <-a:
		if n != 8000000 || len(kicked) != 1 {
			t.Error(n, len(kicked))
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the other TV was never let go")
	}
}

// hangsUp is a TV that hangs up at once.
type hangsUp struct{}

func (hangsUp) Write([]byte) (int, error) { return 0, errHungUp }

// One that no TV reads any more ends, after a while for one to come back.
func TestAConversionNoTVReads(t *testing.T) {
	s, _ := sharingOf(t, "head -c 8000000 /dev/zero", "a")
	const grace = 300 * time.Millisecond
	s.join, s.window, s.stuck = 0, 1<<20, grace
	type retirement struct{ unread, at time.Time }
	retired := make(chan retirement, 1)
	s.log = func(_, line string) {
		if line == "no TV in the broadcast reads the stream any more; ending its conversion" {
			// room logs this under s.mu immediately before retiring. Use its
			// actual timer and decision time; read returns after setting unread,
			// and the test may be rescheduled after either event.
			retired <- retirement{s.unread, time.Now()}
		}
	}
	s.read(context.Background(), s.attach("a", func() {}), hangsUp{})
	soon(t, "it to end", func() bool { return s.is(func() bool { return s.killed && s.buf == nil }) })
	select {
	case end := <-retired:
		if end.unread.IsZero() {
			t.Error("the no-reader timer never started")
		}
		if took := end.at.Sub(end.unread); took < grace {
			t.Error("it ended without waiting:", took)
		}
	default:
		t.Error("the conversion ended without a no-reader retirement decision")
	}
	if s.attach("a", func() {}) != nil {
		t.Error("one that comes back reads what ended")
	}
	if broke, all := s.end([]string{"a"}); broke || all {
		t.Error(broke, all)
	}
}

func TestAConversionThatBreaksOffForAll(t *testing.T) {
	s, _ := sharingOf(t, "head -c 100000 /dev/zero; exit 1", "a")
	if n := <-taking(s, "a"); n != 100000 {
		t.Error(n)
	}
	if broke, all := s.end([]string{"a"}); !broke || all {
		t.Error(broke, all)
	}
	s.kill()
	if broke, _ := s.end([]string{"a"}); broke {
		t.Error("one that was ended broke off")
	}
}

// A TV's own conversion that breaks off is that TV's, and none of the others'.
func TestAConversionOfItsOwnThatBreaksOff(t *testing.T) {
	s, _ := sharingOf(t, `if [ -e "$0.once" ]; then echo cut; exit 1; fi; : > "$0.once"; echo converted`, "127.0.0.1")
	v := &Sent{Convert: s.convert, Shared: s}
	_, get, _ := serving(t, v)
	if _, body := get("GET", v.StreamPath(90, 0)); body != "converted\n" {
		t.Errorf("%q", body)
	}
	s.mu.Lock()
	s.base, s.finished = 5, map[string]bool{}
	s.mu.Unlock()
	if _, body := get("GET", v.StreamPath(90, 0)); body != "cut\n" {
		t.Errorf("%q", body)
	}
	if !v.Failed("127.0.0.1") || v.Failed("192.0.2.9") {
		t.Error("failed for the TV with its own:", v.Failed("127.0.0.1"), "and for the others:", v.Failed("192.0.2.9"))
	}
	if broke, all := s.end([]string{"127.0.0.1"}); !broke || all {
		t.Error("its own conversion:", broke, all)
	}
}

// Over the server: one ffmpeg, and one of its own for a TV that asks when the start has gone.
func TestASharedConversionOverTheServer(t *testing.T) {
	s, ran := sharingOf(t, "echo converted", "127.0.0.1")
	v := &Sent{Convert: s.convert, Shared: s}
	_, get, _ := serving(t, v)
	for range 2 {
		if _, body := get("GET", v.StreamPath(90, 0)); body != "converted\n" {
			t.Errorf("%q", body)
		}
	}
	if got := ran(); len(got) != 1 {
		t.Error(got)
	}
	s.mu.Lock()
	s.base, s.finished = 5, map[string]bool{}
	s.mu.Unlock()
	if _, body := get("GET", v.StreamPath(90, 0)); body != "converted\n" {
		t.Errorf("%q", body)
	}
	if got := ran(); len(got) != 1 || !strings.Contains(got[0], "-ss 90.0 ") {
		t.Error(got)
	}
	if _, all := s.end([]string{"127.0.0.1"}); !all || v.Done() {
		t.Error("it had it all:", all, v.Done())
	}
	// The shared one breaking off for the others is no concern of that TV's
	s.mu.Lock()
	s.failed = true
	s.mu.Unlock()
	if broke, _ := s.end([]string{"127.0.0.1"}); broke {
		t.Error("its own conversion broke off")
	}
	if broke, _ := s.end([]string{"192.0.2.9"}); !broke {
		t.Error("the shared one didn't break off")
	}
	if v.Failed("127.0.0.1") || !v.Failed("192.0.2.9") {
		t.Error("failed for the TV with its own:", v.Failed("127.0.0.1"), "and for the others:", v.Failed("192.0.2.9"))
	}
	v.Back()
	if !s.is(func() bool { return s.killed }) {
		t.Error("it goes on once it's taken back")
	}
}

// A TV in a broadcast that plays but says TRANSITIONING all along (fed a stream slower than it
// plays) is playing once its clock moves; one whose clock stands still is still starting.
func TestATVInABroadcastThatSaysTransitioning(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	w.tvs["a"].stays, w.tvs["b"].stays = true, true
	w.do("play", to, w.film("a.mp4"))
	w.states("a starting", "b starting")
	w.put(func() { w.tvs["a"].say.state, w.tvs["b"].say.state = "TRANSITIONING", "TRANSITIONING" })
	w.until("a playing", func() bool {
		w.put(func() { w.tvs["a"].at += 0.25 })
		return text(w.row("a").Get("state")) == "playing"
	})
	if s := text(w.row("b").Get("state")); s != "starting" {
		t.Error("b is", s)
	}
	var said []string
	w.put(func() {
		for _, l := range w.log {
			if strings.HasPrefix(l, "broadcast: a: starting: ") {
				said = append(said, l)
			}
		}
	})
	if len(said) != 0 { // CAST_DEBUG isn't on
		t.Errorf("%q", said)
	}
}

// With CAST_DEBUG=1, what each TV says while it starts is logged as it changes.
func TestWhatATVInABroadcastSaysWhileItStarts(t *testing.T) {
	w, to := newWall(t, "a dlna")
	w.server.Debug = true
	w.tvs["a"].stays = true
	w.do("play", to, w.film("a.mp4"))
	w.states("a starting")
	said := func() (lines []string) {
		w.put(func() {
			for _, l := range w.log {
				if strings.HasPrefix(l, "broadcast: a: starting: the TV says TRANSITIONING") {
					lines = append(lines, l)
				}
			}
		})
		return lines
	}
	// Its clock moves a second at a time, each once the TV has been looked at: however often
	// that is, each second is said once, and the third look (2 s on) has it playing
	w.put(func() { w.tvs["a"].say.state = "TRANSITIONING" })
	for n := 1; n <= 3; n++ {
		w.until(fmt.Sprintf("line %d", n), func() bool { return len(said()) >= n })
		if n < 3 {
			w.put(func() { w.tvs["a"].at++ })
		}
	}
	w.states("a playing")
	want := []string{"broadcast: a: starting: the TV says TRANSITIONING, at 0:00", "broadcast: a: starting: the TV says TRANSITIONING, at 0:01",
		"broadcast: a: starting: the TV says TRANSITIONING, at 0:02"}
	if got := said(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// An LG in a broadcast still says PLAYING for the video before just after the load: that isn't
// the new video playing until it has said it loads. Another TV's PLAYING is (#629).
func TestABroadcastLGsStalePlaying(t *testing.T) {
	w, to := newWall(t, "a lg", "b dlna")
	w.tvs["a"].stays, w.tvs["b"].stays = true, true
	// STOPPED until they're told what to say: no state at all would count as loading
	w.tvs["a"].say.state, w.tvs["b"].say.state = "STOPPED", "STOPPED"
	w.do("play", to, w.film("a.mp4"))
	w.states("a starting", "b starting")
	w.put(func() { w.tvs["a"].say.state, w.tvs["b"].say.state = "PLAYING", "PLAYING" })
	w.states("b playing")
	for range 3 { // looks, not time: the wall's clock stands, however slow the machine (#639)
		w.lookedAt("a")
		if s := text(w.row("a").Get("state")); s != "starting" {
			t.Fatalf("the LG saying PLAYING for the video before is %s", s)
		}
	}
	w.put(func() { w.tvs["a"].say.state = "TRANSITIONING" }) // it loads
	w.lookedAt("a")
	w.put(func() { w.tvs["a"].say.state = "PLAYING" })
	w.states("a playing", "b playing")
}

// An LG in a broadcast that has played the video before says PLAYING at once, its clock at 0:00
// for some 7 s as it plays: it counts on from when that PLAYING is believed (stillPlaying after
// it) until its clock moves, as the queue's player does. Another TV's 0:00 stands (#636).
func TestABroadcastLGsStandingClockRunsOn(t *testing.T) {
	w, to := newWall(t, "a lg", "b dlna")
	w.tvs["a"].stays, w.tvs["b"].stays = true, true
	// STOPPED until they're told what to say: no state at all would count as loading
	w.tvs["a"].say.state, w.tvs["b"].say.state = "STOPPED", "STOPPED"
	w.do("play", to, w.film("a.mp4"))
	w.states("a starting", "b starting")
	w.put(func() { w.tvs["a"].say.state, w.tvs["b"].say.state = "PLAYING", "PLAYING" })
	w.states("b playing")
	looks := func() { w.lookedAt("a", "b") }
	looks() // a has said PLAYING: 0 s
	for s := 1; s <= 12; s++ {
		if s >= 10 { // past the load's grace, its clock stands at 0:00 for a look more
			w.put(func() { w.tvs["a"].at = float64(s - 3) }) // what it says goes: 7, as it was at 8
		}
		w.pass(time.Second)
		looks()
		if s < 2 {
			if state := text(w.row("a").Get("state")); state != "starting" {
				t.Fatalf("%d s after the LG said PLAYING: %s", s, state)
			}
			continue
		}
		want := s - 2 // from when its PLAYING was believed
		if s > 10 {   // (at 10 it's a second behind the count, which waits for it: #666)
			want = s - 3
		}
		if got, b := w.place("a"), w.place("b"); text(w.row("a").Get("state")) != "playing" || got != want || b != 0 {
			t.Errorf("%d s after the TVs said PLAYING at 0:00: the LG %s at %d, want %d; the other at %d", s, text(w.row("a").Get("state")), got, want, b)
		}
	}
}

// A broadcast LG's stand in a conversion it had been fetching for a while (after a jump, say)
// counts on by itself: the stream's reads don't take over once its clock has stood still for
// 5 s, which would set it back (#636).
func TestABroadcastLGsStandInAStream(t *testing.T) {
	stand := time.Unix(1_800_000_000, 0)
	now := stand
	fetch := &Fetch{First: stand.Add(-20 * time.Second), Last: stand, Bytes: 1}
	sent := &Sent{fetches: map[string]*Fetch{flowFixtureIP: fetch}}
	g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(),
		formats: map[bool]*format{false: {sent: sent}}, changed: func() {}}
	m := &member{g: g, tv: tv{screen: &stage{say: looked{state: "PLAYING"}}}, kind: "lg", via: "dlna", state: "playing",
		on: memberOn{mode: "stream", length: 600}, pos: memberPosition{seen: stand, stand: stand}, device: memberDevice{ips: []string{flowFixtureIP}}}
	m.heard.clock.observe(0, stand.Add(stillPlaying)) // as it was taken to play, its clock at 0:00
	for s := 1; s <= int(standsFor.Seconds()); s++ {
		now = stand.Add(time.Duration(s) * time.Second)
		fetch.Last, fetch.Bytes = now, fetch.Bytes+1024
		m.look()
		if got := m.shown(); got != float64(s) {
			t.Errorf("%d s after the LG said PLAYING, at 0:00 as it fetches: at %g", s, got)
		}
	}
}

// wallStand has a broadcast play on an LG that has played the video before: it says STOPPED, then
// PLAYING at 0:00. It returns once the LG has said PLAYING, at 0 s, and then for 7 s: status at
// 5 (#636).
func wallStand(t *testing.T) *wall {
	t.Helper()
	w, to := newWall(t, "a lg")
	w.tvs["a"].stays = true
	w.tvs["a"].say.state = "STOPPED"
	w.do("play", to, w.film("a.mp4"))
	w.states("a starting")
	w.put(func() { w.tvs["a"].say.state = "PLAYING" })
	w.lookedAt("a") // it has said PLAYING: 0 s
	for range 7 {
		w.pass(time.Second)
		w.lookedAt("a")
	}
	if got := w.place("a"); got != 5 {
		t.Fatalf("7 s after the LG said PLAYING, at 0:00: at %d", got)
	}
	return w
}

// A broadcast paused while an LG's clock stands at 0:00 after the load stays where it was said
// to be, though the TV says 0:00 as it's paused, and goes on from there: up to standsFor from
// when the stand began, not afresh (#636).
func TestABroadcastPausedInAStand(t *testing.T) {
	w := wallStand(t)
	looks := func() { w.lookedAt("a") }
	w.do("pause", nil)
	w.states("a paused")
	for range 3 {
		w.pass(graceSeek)
		looks()
		if got := w.place("a"); got != 5 {
			t.Errorf("paused, the TV at 0:00: at %d", got)
		}
	}
	w.do("resume", nil)
	w.states("a playing")
	// 6, 7, 8, then 8 (standsFor from the stand's start, as the resume's grace lasts), then the
	// TV's 0:00
	for _, want := range []int{6, 7, 8, 8, 0} {
		w.pass(time.Second)
		looks()
		if got := w.place("a"); got != want {
			t.Errorf("resumed, the TV at 0:00: at %d, want %d", got, want)
		}
	}
}

// A broadcast LG's stand ends on a look that finds it stopped: it then goes by the TV's clock,
// and doesn't count on again from the PLAYING (#636).
func TestABroadcastLGsStandEndsWhenItStops(t *testing.T) {
	for _, state := range []string{"STOPPED", "NO_MEDIA_PRESENT"} {
		t.Run(state, func(t *testing.T) {
			w := wallStand(t)
			w.put(func() { w.tvs["a"].say.state = state })
			w.lookedAt("a")
			w.put(func() { w.tvs["a"].say.state = "PLAYING" })
			for range 2 {
				w.pass(time.Second)
				w.lookedAt("a")
				if got := w.place("a"); got != 0 {
					t.Errorf("once it said %s: at %d, not the TV's 0", state, got)
				}
			}
		})
	}
}

// Paused in a stand, a broadcast LG holds where it was said to be; once the TV's clock comes to
// there, what it says goes again. A resume from its own remote goes by the TV's at once (#636).
func TestABroadcastLGPausedInAStandGoesByTheTV(t *testing.T) {
	for _, tc := range []string{"its clock catches up", "its own remote resumes it"} {
		t.Run(tc, func(t *testing.T) {
			w := wallStand(t)
			w.do("pause", nil)
			w.states("a paused")
			w.pass(graceSeek + time.Second)
			w.lookedAt("a")
			if got := w.place("a"); got != 5 {
				t.Fatalf("paused at 5, the TV at 0:00: at %d", got)
			}
			if tc == "its clock catches up" {
				w.put(func() { w.tvs["a"].at = 5 })
				w.pass(time.Second)
				w.lookedAt("a")
				w.put(func() { w.tvs["a"].at = 2 }) // then it's taken back
			} else {
				w.put(func() { w.tvs["a"].say.state, w.tvs["a"].at = "PLAYING", 2 })
			}
			w.pass(time.Second)
			w.lookedAt("a")
			want := map[bool]string{true: "paused", false: "playing"}[tc == "its clock catches up"]
			if got, state := w.place("a"), text(w.row("a").Get("state")); got != 2 || state != want {
				t.Errorf("the TV at 2: %s at %d, want %s at 2", state, got, want)
			}
		})
	}
}

// A broadcast LG's stand goes on through a look that says PLAYING but not where it is (#636).
func TestABroadcastLGsStandGoesOnThroughAnUnknownPosition(t *testing.T) {
	w := wallStand(t) // status at 5, past the load's grace
	w.pass(time.Second)
	w.lookedAt("a")
	w.put(func() { w.tvs["a"].unknown = true })
	w.pass(time.Second)
	w.lookedAt("a")
	w.put(func() { w.tvs["a"].unknown = false })
	w.pass(time.Second)
	w.lookedAt("a")
	if got := w.place("a"); got != 8 {
		t.Errorf("a look that didn't say where it was ended its stand: at %d, want 8", got)
	}
}

// A broadcast LG's clock standing mid-play, as it says LG_TRANSITIONING, counts on from its last
// moving look up to runOn, as the queue's player does; another TV's goes by its clock (#664).
func TestABroadcastLGsClockStandingMidPlayRunsOn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		then  float64 // where its clock says it is after 5 s at 0:10
		holds bool    // status holds at 15 until the TV's clock comes on to it
	}{
		{"its clock catches up", 15, false},
		{"its clock comes back behind", 11, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, to := newWall(t, "a lg", "b dlna")
			w.tvs["a"].stays, w.tvs["b"].stays = true, true
			w.tvs["a"].say.state, w.tvs["b"].say.state = "STOPPED", "STOPPED"
			w.do("play", to, w.film("a.mp4"))
			w.states("a starting", "b starting")
			w.put(func() { w.tvs["a"].say.state, w.tvs["b"].say.state = "PLAYING", "PLAYING" })
			for s := 1; s <= 10; s++ { // both play, their clocks moving, past the load's grace
				w.goesTo(float64(s), "a", "b")
				w.lookedAt("a", "b")
			}
			w.states("a playing", "b playing")
			if a := w.place("a"); a != 10 {
				t.Fatalf("the LG playing at 10: status at %d", a)
			}
			last := 10
			step := func(when string, want int) {
				t.Helper()
				got := w.place("a")
				if text(w.row("a").Get("state")) != "playing" || got != want {
					t.Errorf("%s: the LG %s at %d, want %d", when, text(w.row("a").Get("state")), got, want)
				}
				if got < last-1 {
					t.Errorf("%s: status went back from %d to %d", when, last, got)
				}
				last = got
			}
			w.put(func() { w.tvs["a"].say.state = "LG_TRANSITIONING" })
			// before the wall's clock moves: a look still bringing PLAYING at 10 would otherwise
			// land a second on, and the run-on count from there
			w.lookedAt("a")
			for i := 1; i <= 5; i++ {
				w.goesTo(float64(10+i), "b")
				w.lookedAt("a", "b")
				step(fmt.Sprintf("%d s into LG_TRANSITIONING at 0:10", i), 10+i)
				if b := w.place("b"); b != 10+i {
					t.Errorf("the other TV at %d, want %d", b, 10+i)
				}
			}
			w.put(func() { w.tvs["a"].say.state, w.tvs["a"].at, w.at = "PLAYING", tc.then, w.at.Add(time.Second) }) // at once: see goesTo
			w.lookedAt("a")
			if !tc.holds {
				step("its clock moves again", int(tc.then))
				return
			}
			step("its clock comes back behind", 15)
			for at := tc.then + 1; at <= 17; at++ {
				w.goesTo(at, "a")
				w.lookedAt("a")
				want := max(15, int(at))
				step(fmt.Sprintf("the TV at %g", at), want)
			}
		})
	}
}

// wallMid has a broadcast play on an LG, and on a DLNA TV beside it, their clocks moving to 0:10.
func wallMid(t *testing.T) *wall {
	t.Helper()
	w, to := newWall(t, "a lg", "b dlna")
	w.tvs["a"].stays, w.tvs["b"].stays = true, true
	w.tvs["a"].say.state, w.tvs["b"].say.state = "STOPPED", "STOPPED"
	w.do("play", to, w.film("a.mp4"))
	w.states("a starting", "b starting")
	w.put(func() { w.tvs["a"].say.state, w.tvs["b"].say.state = "PLAYING", "PLAYING" })
	for s := 1; s <= 10; s++ {
		w.goesTo(float64(s), "a", "b")
		w.lookedAt("a", "b")
	}
	w.states("a playing", "b playing")
	w.lgAt("playing at 0:10", 10)
	return w
}

// lgAt is whether the LG is where it should be, as clients are told.
func (w *wall) lgAt(when string, want int) {
	w.t.Helper()
	if got := w.place("a"); got != want {
		w.t.Errorf("%s: the LG at %d, want %d", when, got, want)
	}
}

// stands has the LG say this, its clock standing, and then so many seconds go by.
func (w *wall) stands(state string, seconds int) {
	w.t.Helper()
	w.put(func() { w.tvs["a"].say.state = state })
	w.lookedAt("a") // before the wall's clock moves: a look on its way still brings what it said
	for range seconds {
		w.pass(time.Second)
		w.lookedAt("a")
	}
}

// A broadcast LG's run-on counts from the look its clock last moved at, not from a later look
// that said PLAYING at the same second. One whose clock stood longer than runOn had stopped, and
// doesn't run on (#664): status is a second on by then, at most, and stays there (#753).
func TestABroadcastLGsRunOnCountsFromItsClocksLastMove(t *testing.T) {
	for _, tc := range []struct{ playing, want int }{{1, 12}, {6, 11}} {
		t.Run(fmt.Sprintf("PLAYING at 0:10 for %d s more", tc.playing), func(t *testing.T) {
			w := wallMid(t)
			w.stands("PLAYING", tc.playing)
			w.lgAt("PLAYING, its clock standing", 11)
			w.stands("LG_TRANSITIONING", 1)
			w.lgAt("1 s into LG_TRANSITIONING", tc.want)
		})
	}
}

// While status holds where an LG's run-on came to, its clock behind, that's where it is for a
// resync and a seek by so much too (#664).
func TestABroadcastLGsHoldIsWhereCommandsGoFrom(t *testing.T) {
	for _, tc := range []struct {
		cmd  []string
		want string
	}{{[]string{"resync"}, "seek 15"}, {[]string{"seek", "+10"}, "seek 25"}} {
		t.Run(tc.cmd[0], func(t *testing.T) {
			w := wallMid(t)
			w.stands("LG_TRANSITIONING", 5)
			w.stands("PLAYING", 2)
			w.lgAt("its clock came back behind", 15)
			w.put(func() { w.tvs["b"].told = nil })
			w.do(tc.cmd[0], nil, tc.cmd[1:]...)
			w.until("b's seek", func() (done bool) {
				w.put(func() { done = len(w.tvs["b"].told) > 0 })
				return done
			})
			w.told("b", tc.want)
		})
	}
}

// Paused as an LG's run-on counts, or as status holds where that came to, a broadcast stays
// there, though the TV's clock is behind; resumed, it holds on until the TV's clock comes on to
// it (#664).
func TestABroadcastLGPausedMidPlayStaysWhereItWas(t *testing.T) {
	for _, tc := range []string{"as it counts", "as it holds", "its own remote", "its own remote, not saying where"} {
		t.Run(tc, func(t *testing.T) {
			w := wallMid(t)
			w.stands("LG_TRANSITIONING", 4)
			w.lgAt("4 s into LG_TRANSITIONING", 14)
			switch tc {
			case "as it holds":
				w.stands("PLAYING", 1) // seen before the second goes by
				w.lgAt("its clock came back behind", 14)
				w.do("pause", nil)
			case "as it counts":
				w.do("pause", nil)
			default:
				w.put(func() { w.tvs["a"].unknown = tc != "its own remote" })
				w.stands("PAUSED_PLAYBACK", 0)
			}
			w.states("a paused")
			const want = 14
			w.lgAt("paused", want)
			w.put(func() { w.tvs["a"].unknown = false })
			w.pass(graceSeek + time.Second)
			w.lookedAt("a")
			w.lgAt("paused, the TV at 0:10", want)
			w.do("pause", nil) // from beam too, for a resume to go on from
			w.lookedAt("a")
			w.do("resume", nil)
			w.states("a playing")
			w.lgAt("resumed", want)
			w.pass(graceSeek + time.Second)
			w.lookedAt("a")
			w.lgAt("resumed, the TV at 0:10", want)
			w.goesTo(float64(want-1), "a")
			w.lookedAt("a")
			w.lgAt("the TV has come on to it, within a second", want)
			w.goesTo(want+1, "a")
			w.lookedAt("a")
			w.lgAt("the TV past it", want+1)
		})
	}
}

// A seek ends a broadcast LG's run-on: its clock there hasn't been seen to move yet (#664).
func TestASeekEndsABroadcastLGsRunOn(t *testing.T) {
	w := wallMid(t)
	w.stands("LG_TRANSITIONING", 2)
	w.do("seek", nil, "100")
	w.until("the seek", func() bool { return w.place("a") == 100 })
	w.pass(graceSeek)
	w.stands("LG_TRANSITIONING", 3)
	w.lgAt("loading at the target", 100)
}

// A look that doesn't say where an LG is doesn't end its run-on, nor take status back (#664).
func TestABroadcastLGsRunOnGoesThroughAnUnknownPosition(t *testing.T) {
	w := wallMid(t)
	w.stands("LG_TRANSITIONING", 2)
	w.put(func() { w.tvs["a"].unknown = true })
	w.stands("LG_TRANSITIONING", 1)
	w.lgAt("a look that didn't say where", 13)
	w.stands("PLAYING", 1)
	w.lgAt("another, PLAYING", 14)
	w.stands("LG_TRANSITIONING", 0) // seen before it says where: a PLAYING at 0:10 would end the run-on
	w.put(func() { w.tvs["a"].unknown = false })
	w.stands("LG_TRANSITIONING", 1)
	w.lgAt("it says where again", 15)
	w.put(func() { w.tvs["a"].unknown = true })
	w.stands("LG_TRANSITIONING", 3)
	w.lgAt("past runOn", 15)
}

// wallSeeks has a broadcast play on an LG and another DLNA TV, their clocks running to 12 s, then
// seek to `to`. It returns once both have taken the seek.
func wallSeeks(t *testing.T, to int) *wall {
	t.Helper()
	w, group := newWall(t, "a lg", "b dlna")
	w.plays(group, w.film("a.mp4"))
	for s := 1; s <= 12; s++ { // past the load's grace, their clocks running
		w.goesTo(float64(s), "a", "b")
		w.lookedAt("a", "b")
	}
	if a, b := w.place("a"), w.place("b"); a != 12 || b != 12 {
		t.Fatalf("at %d and %d, not 12", a, b)
	}
	w.do("seek", nil, fmt.Sprint(to))
	w.told("a", fmt.Sprint("seek ", to))
	w.told("b", fmt.Sprint("seek ", to))
	return w
}

// After a seek, a broadcast's TVs go on from where they were taken through graceSeek, then go
// over to their clocks (#645): on the real LG's numbers, its clock goes on 1.5 s after it took
// the seek; the other's at once. Looked at and read each quarter second, neither steps back
// more than 1 s, jumps on more than 1 s, or stands for more than about 1 s.
func TestABroadcastGoesOnThroughASeeksGrace(t *testing.T) {
	for _, to := range []int{0, 120} {
		t.Run(fmt.Sprint("to ", to), func(t *testing.T) {
			w := wallSeeks(t, to)
			read := map[string][]float64{}
			var said []string
			for quarter := 1; quarter <= 48; quarter++ {
				s := float64(quarter) / 4 // since the TVs took the seek
				w.put(func() {
					w.tvs["a"].at = float64(to) + math.Floor(max(0, s-1.5))
					w.tvs["b"].at = float64(to) + math.Floor(s)
					w.at = w.at.Add(250 * time.Millisecond) // at once: see goesTo
				})
				w.lookedAt("a", "b")
				for _, name := range []string{"a", "b"} {
					read[name] = append(read[name], float64(w.place(name)))
				}
				said = append(said, fmt.Sprintf("%g and %g at %gs", read["a"][quarter-1], read["b"][quarter-1], s))
			}
			for name, end := range map[string]float64{"a": float64(to) + 10, "b": float64(to) + 12} {
				wrong := steady(read[name])
				if last := read[name][len(read[name])-1]; wrong == "" && last != end {
					wrong = fmt.Sprintf("at %g, not the TV's %g", last, end)
				}
				if wrong != "" {
					t.Errorf("%s: %s: %s", name, wrong, strings.Join(said, ", "))
				}
			}
		})
	}
}

// Through a seek's grace, a broadcast's TV that doesn't answer goes on no further than
// seekRunsFor from where it was taken (#645). Looked at once a second, however slow the machine:
// after looksLost looks with no answer the TV counts as lost.
func TestABroadcastSeeksCountGoesNoFurtherThanItsCap(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		t.Run(kind, func(t *testing.T) {
			m, screen, now := playing(kind)
			m.g.from, m.order.jump = 120, true
			if err := m.catchUp(); err != nil {
				t.Fatal(err)
			}
			screen.say.state = "?"
			for range 10 {
				*now = now.Add(time.Second)
				m.look()
			}
			if at := m.shown(); m.state != "playing" || at != 126 { // the grace, and 2 s more
				t.Errorf("10 s after the seek, no answer: %s at %g, not playing at 126", m.state, at)
			}
		})
	}
}

// A broadcast's TV that says it has stopped in a seek's grace goes on no further: what it says
// goes again, as before the seek (#645).
func TestABroadcastSeeksCountEndsWhenItStops(t *testing.T) {
	w := wallSeeks(t, 120)
	w.pass(2 * time.Second)
	w.lookedAt("a", "b")
	w.put(func() { w.tvs["a"].say.state, w.tvs["b"].say.state = "STOPPED", "STOPPED" })
	w.lookedAt("a", "b")
	a, b := w.place("a"), w.place("b")
	w.pass(time.Second)
	w.lookedAt("a", "b")
	if a2, b2 := w.place("a"), w.place("b"); a2 != a || b2 != b {
		t.Errorf("stopped 2 s after the seek: from %d and %d on to %d and %d", a, b, a2, b2)
	}
}

// A broadcast paused in a seek's grace stops where it was said to be, not at the target (#645).
func TestABroadcastPausedInASeeksGrace(t *testing.T) {
	w := wallSeeks(t, 120)
	w.pass(3 * time.Second)
	w.do("pause", nil)
	w.states("a paused", "b paused")
	if a, b := w.place("a"), w.place("b"); a != 122 || b != 123 {
		t.Fatalf("paused 3 s after the seek: the LG at %d, the other at %d; want 122 and 123", a, b)
	}
}

// A pause from a broadcast LG's own remote while its clock stands at 0:00 after the load holds
// where it was said to be, as a pause from beam does: the TV's 0:00 as it's paused isn't where
// it is (#645).
func TestABroadcastLGPausedFromItsRemoteInAStand(t *testing.T) {
	w := wallStand(t)
	w.pass(2 * time.Second) // past the load's grace: at 7
	w.lookedAt("a")
	was := w.place("a")
	w.put(func() { w.tvs["a"].say.state = "PAUSED_PLAYBACK" }) // from its own remote
	w.pass(time.Second)
	w.lookedAt("a")
	w.states("a paused")
	paused := w.place("a")
	if paused < was || paused > was+1 {
		t.Fatalf("paused from the remote at %d: at %d", was, paused)
	}
	for range 3 {
		w.pass(graceSeek)
		w.lookedAt("a")
		if got, state := w.place("a"), text(w.row("a").Get("state")); got != paused || state != "paused" {
			t.Errorf("paused, the TV at 0:00: %s at %d, not %d", state, got, paused)
		}
	}
}

// A broadcast resumed goes on from where it was paused through graceSeek, as after a seek, then
// goes over to the TVs' clocks (#645). The real LG's clock goes on at once after a resume
// (2026-12-22, 3 rounds). Looked at and read each quarter second, neither the LG nor the other
// steps back more than 1 s, jumps on more than 1 s, stands for more than about 1 s, or is ahead
// of the picture or 1 s behind it.
func TestABroadcastGoesOnThroughAResumesGrace(t *testing.T) {
	w, group := newWall(t, "a lg", "b dlna")
	w.plays(group, w.film("a.mp4"))
	for s := 1; s <= 12; s++ { // past the load's grace, their clocks running
		w.goesTo(float64(s), "a", "b")
		w.lookedAt("a", "b")
	}
	w.do("pause", nil)
	w.states("a paused", "b paused")
	w.pass(graceSeek + time.Second)
	w.lookedAt("a", "b")
	if a, b := w.place("a"), w.place("b"); a != 12 || b != 12 {
		t.Fatalf("paused at %d and %d, not 12", a, b)
	}
	w.do("resume", nil)
	w.states("a playing", "b playing")
	read := map[string][]float64{}
	var said []string
	for quarter := 1; quarter <= 48; quarter++ {
		s := float64(quarter) / 4 // since the resume
		w.put(func() {            // at once: see goesTo
			w.tvs["a"].at, w.tvs["b"].at = 12+math.Floor(s), 12+math.Floor(s)
			w.at = w.at.Add(250 * time.Millisecond)
		})
		w.lookedAt("a", "b")
		for _, name := range []string{"a", "b"} {
			got := float64(w.place(name))
			read[name] = append(read[name], got)
			if got > 12+s || got <= 12+s-1 {
				t.Errorf("%s, %g s after the resume, at %g: the picture is at %g", name, s, got, 12+s)
			}
		}
		said = append(said, fmt.Sprintf("%g and %g at %gs", read["a"][quarter-1], read["b"][quarter-1], s))
	}
	for _, name := range []string{"a", "b"} {
		wrong := steady(read[name])
		if last := read[name][len(read[name])-1]; wrong == "" && last != 24 {
			wrong = fmt.Sprintf("at %g, not the TV's 24", last)
		}
		if wrong != "" {
			t.Errorf("%s: %s: %s", name, wrong, strings.Join(said, ", "))
		}
	}
}

// An Android TV without Google Cast opens the link in its own YouTube app, as an LG or a Samsung does (#861).
// One with it goes that way, and a TV with no such app is cast to.
func TestAnAndroidTVsOwnYouTubeAppInABroadcast(t *testing.T) {
	const link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	w, to := newWall(t, "den androidtv", "cast androidtv cast", "old dlna")
	w.prep.visit = nowhere
	w.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
		return &Link{Title: "A song", Info: Info{Streams: []Stream{}}}, nil
	}
	w.do("play", to, link)
	w.states("den playing", "cast playing", "old playing")
	if mode := text(w.row("den").Get("mode")); mode != "tvapp" {
		t.Errorf("den is played to by %q", mode)
	}
	if h := w.last("cast"); h.app != "dQw4w9WgXcQ" {
		t.Errorf("cast was given %+v", h)
	}
	if h := w.last("old"); h.url == "" {
		t.Errorf("old was given %+v", h)
	}
	w.do("stop", nil)
	w.put(func() { slices.Sort(w.ran) })
	if want := []string{"den|tv stop|", "den|tv youtube --stdin|" + link + "\n"}; !slices.Equal(w.ran, want) {
		t.Errorf("%q", w.ran)
	}
}
