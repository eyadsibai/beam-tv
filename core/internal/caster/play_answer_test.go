//go:build linux || darwin

package caster

import (
	"context"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// hurry is how much faster the caster's clock goes in these tests than the TV's: a minute is 2 s.
const hurry = 30

// What a cast does when the TV refuses Play, holds it, loses it, or takes it and plays nothing: it's
// loaded and played once, and is given up after its minute with what the TV did (#770). An LG that
// answers an error 30 s after Play, or loads for 40 s, plays, and isn't given up.
func TestACastWhosePlayGoesWrong(t *testing.T) {
	const never = time.Hour
	for _, c := range []struct {
		name  string
		load  lg.Load // in the caster's time
		fault string
		why   string // "" for one that plays
	}{
		{name: "held for 30 s, then an error, and it plays", load: lg.Load{Held: 30 * time.Second, Unknown: 15 * time.Second}},
		{name: "loads for 40 s, then plays", load: lg.Load{Unknown: 40 * time.Second}},
		{name: "held for 30 s, then an error, and it loads on", load: lg.Load{Held: 30 * time.Second, Unknown: never},
			why: "The TV fetched the start of the video but didn't play it: it answered Play with HTTP 500, UPnP error 501"},
		{name: "held for more than a minute", load: lg.Load{Held: 90 * time.Second, Unknown: never},
			why: "The TV fetched the start of the video but didn't play it, and never answered Play"},
		{name: "answered, and it loads on", load: lg.Load{Unknown: never},
			why: "The TV fetched the start of the video but didn't play it"},
		{name: "stopped by itself a moment later", load: lg.Load{Unknown: never}, fault: lg.PlayStops,
			why: "The TV fetched the start of the video but didn't play it"},
		{name: "refused", fault: lg.PlayRefused,
			why: "The TV didn't start playing: it answered Play with HTTP 500, UPnP error 701. If it never fetched the video, run: rimokon firewall"},
		{name: "lost", fault: lg.PlayLost,
			why: "The TV didn't start playing, and never answered Play. If it never fetched the video, run: rimokon firewall"},
	} {
		for _, group := range []bool{false, true} {
			t.Run(c.name+map[bool]string{true: ", broadcast"}[group], func(t *testing.T) {
				simtest.Alone(t)
				sim, err := lg.Start(lg.Options{DLNA: true, LoadTransition: c.load.Scaled(1. / hurry), PlayFault: c.fault})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { sim.Close() })
				k := newTable(t)
				k.finder.dlna = func(ctx context.Context, host string, port int) (screen, error) {
					p, err := dlna.FindPlayer(ctx, host, port)
					if err != nil {
						return nil, err
					}
					return &dlnaScreen{p: p}, nil
				}
				k.finder.stands = func(_ context.Context, host string) []string { return []string{host, "127.0.0.1"} } // what it fetches from
				k.finder.kind = func(string) string { return "lg" }
				began := time.Now()
				k.now = func() time.Time { return k.clock.Add(time.Since(began) * hurry) }
				k.server.now, k.nap = k.now, func(d time.Duration) { time.Sleep(d / hurry) }
				k.pace.look = time.Second / hurry
				to := py.NewObject().Set("host", sim.Host()).Set("tv", "a")
				if group {
					to = py.NewObject().Set("group", []any{py.NewObject().Set("name", "a").Set("kind", "lg").Set("host", sim.Host()).Set("via", "dlna")})
				}
				k.do("play", to, k.film("a.mp4"))
				state, message := "", ""
				for end := time.Now().Add(20 * time.Second); state != "playing" && state != "error"; time.Sleep(time.Second / hurry) {
					if time.Now().After(end) {
						t.Fatalf("it's still %s (%s)", state, message)
					}
					for len(k.posted) > 0 {
						(<-k.posted)()
					}
					k.Poll()
					st := k.Status().State
					if rows := listed(st.Get("group")); group && len(rows) == 1 {
						st = py.AsObject(rows[0])
					}
					state, message = text(st.Get("state")), text(st.Get("message"))
				}
				if want := map[bool]string{true: "playing", false: "error"}[c.why == ""]; state != want || message != c.why {
					t.Errorf("it's %s (%s), not %s (%s)", state, message, want, c.why)
				}
				if took := k.now().Sub(k.clock); c.why != "" && (took < startWait || took > 2*startWait) {
					t.Errorf("it was given up after %s", took)
				}
				sent := slices.DeleteFunc(sim.State().DLNA.Actions, func(a string) bool { return a != "SetAVTransportURI" && a != "Play" })
				if got := strings.Join(sent, " "); got != "SetAVTransportURI Play" {
					t.Errorf("the TV was sent %s", got)
				}
			})
		}
	}
}

// A TV that takes the video and then answers no look is given up after the same minute, not after the
// three it takes to be lost as it plays; but not for a look or two without an answer (#770).
func TestATVThatFallsSilentAsItStarts(t *testing.T) {
	const why = "The TV took the video, then stopped answering"
	t.Run("on one TV", func(t *testing.T) {
		k := newTable(t)
		k.do("play", on("192.0.2.1"), k.film("a.mp4"))
		k.settle()
		tv := k.tvs["192.0.2.1"]
		tv.say = looked{state: "?"}
		for range 10 { // each look takes 5 s, and it's looked at a second later
			k.after(6 * time.Second)
		}
		k.is("starting", "Starting on the TV…")
		k.after(6 * time.Second)
		k.is("error", why)
		k.told(tv, "load", "stop")
	})
	t.Run("no answer now and then", func(t *testing.T) {
		k := newTable(t)
		k.do("play", on("192.0.2.1"), k.film("a.mp4"))
		k.settle()
		tv := k.tvs["192.0.2.1"]
		k.after(59 * time.Second)
		tv.say = looked{state: "?"}
		k.after(2 * time.Second)
		k.after(time.Second)
		k.is("starting", "Starting on the TV…")
		tv.say = looked{state: "PLAYING"}
		k.after(time.Second)
		k.is("playing", "")
	})
	t.Run("in a broadcast", func(t *testing.T) {
		now := time.Unix(1_800_000_000, 0)
		screen := &stage{say: looked{state: "?"}}
		g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), server: &Server{}, changed: func() {}, log: func(string, string) {},
			formats: map[bool]*format{false: {sent: &Sent{}}}}
		m := &member{g: g, name: "a", tv: tv{screen: screen}, via: "dlna", on: memberOn{mode: "direct"}}
		g.members = []*member{m}
		m.starting()
		for range 10 {
			now = now.Add(6 * time.Second)
			m.look()
		}
		if m.state != "starting" {
			t.Fatalf("it's %s (%s)", m.state, m.message)
		}
		now = now.Add(6 * time.Second)
		if m.look(); m.state != "error" || m.message != why || !slices.Equal(screen.told, []string{"stop"}) {
			t.Errorf("it's %s (%s), told %q", m.state, m.message, screen.told)
		}
	})
}

// With CAST_DEBUG=1 the log has what a Cast device answered to the load, which starts a video there,
// and to Play, and how long that took: no address, and nothing without it (#770).
func TestWhatACastDeviceAnswersIsLogged(t *testing.T) {
	for _, debug := range []bool{true, false} {
		for name, said := range map[string]struct {
			err  error
			want string
		}{
			"answered": {nil, `DEBUG Load: answered after \d+\.\ds\nDEBUG Play: answered after \d+\.\ds\n`},
			"refused":  {errors.New("it can't get http://192.0.2.9/secret"), `DEBUG Load: it can't get the link after \d+\.\ds\nDEBUG Play: it can't get the link after \d+\.\ds\n`},
		} {
			log := ""
			c := &castScreen{s: says{said.err}, log: func(string, string) {}}
			if debug {
				c.answered = func(level, line string) { log += level + " " + line + "\n" }
			}
			c.load(handed{url: "http://192.0.2.9/secret"})
			c.play(time.Second)
			if want := map[bool]string{true: said.want}[debug]; !regexp.MustCompile("^" + want + "$").MatchString(log) {
				t.Errorf("%s, debug %v: %q", name, debug, log)
			}
		}
	}
}

// says is a Cast device that answers everything so.
type says struct{ err error }

func (s says) Do(time.Duration, *py.Object) (*py.Object, error) { return py.NewObject(), s.err }
func (says) Gone() bool                                         { return false }
func (says) Close()                                             {}

// A TV that has been sent some of a file gets through the firewall: one that only asked about it, or
// another TV, says nothing of that (#770).
func TestWhoHasBeenSentSomeOfAFile(t *testing.T) {
	file := t.TempDir() + "/a.mp4"
	if err := os.WriteFile(file, []byte("a video"), 0o600); err != nil {
		t.Fatal(err)
	}
	v := &Sent{File: file}
	_, get, _ := serving(t, v)
	get("HEAD", v.FilePath())
	if v.Reached() {
		t.Error("it only asked how long it is")
	}
	get("GET", v.FilePath(), "Range", "bytes=2-4")
	for _, c := range []struct {
		ips  []string
		want bool
	}{{nil, true}, {[]string{"192.0.2.1"}, false}, {[]string{"192.0.2.1", "127.0.0.1"}, true}} {
		if v.Reached(c.ips...) != c.want {
			t.Errorf("at %q: %v", c.ips, !c.want)
		}
	}
}
