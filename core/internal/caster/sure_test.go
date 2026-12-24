package caster

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// Status counts on through a seek's or resume's grace, and as an LG's clock stands: that's to
// show. What's kept to resume from, whether a video is over and where other TVs are taken go by
// where the TV last said it was, or was taken to (#645).

// pausedInGrace has the table play two videos, and the first paused from beam 3 s after a seek to
// there, or a resume there, no look having said where it is since: status is past it.
func pausedInGrace(t *testing.T, k *table, kind, after string, at float64) *stage {
	t.Helper()
	k.finder.kind = func(string) string { return kind }
	k.do("play", on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.length = 600
	tv.say = looked{state: "TRANSITIONING"}
	k.after(time.Second)
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("playing", "")
	k.after(graceLoad)
	if after == "seek" {
		k.do("seek", nil, fmt.Sprint(at))
	} else {
		tv.at = at
		k.after(time.Second)
		k.do("pause", nil)
		k.after(graceSeek + time.Second)
		k.do("resume", nil)
	}
	tv.say, tv.unknown = looked{state: "PLAYING"}, true
	for range 3 {
		k.after(time.Second)
	}
	k.do("pause", nil)
	if got := number(k.Status().State.Get("position")); got <= at+1 || got > at+3 {
		t.Fatalf("paused 3 s after the %s at %g: status at %g", after, at, got)
	}
	return tv
}

func TestAPauseInTheGraceKeepsThePlaceTheTVHad(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		for _, after := range []string{"seek", "resume"} {
			t.Run(kind+", "+after, func(t *testing.T) {
				k := newTable(t)
				pausedInGrace(t, k, kind, after, 538) // the last minute is from 540
				src := k.current().Src
				k.do("stop", nil)
				if got := k.positions.Saved(src); got != 538 {
					t.Errorf("stopped as the TV was last at 538 of 600: it would resume from %d", got)
				}
			})
		}
	}
}

// Paused, resumed and paused again before the TV says where it is, what's kept is still where it
// last was, and status goes on from where it stood.
func TestPausesInTheGraceDontAddUp(t *testing.T) {
	k := newTable(t)
	pausedInGrace(t, k, "dlna", "seek", 537)
	k.do("resume", nil)
	k.after(2 * time.Second)
	k.do("pause", nil)
	if got := number(k.Status().State.Get("position")); got != 542 {
		t.Errorf("3 s, a pause and 2 s from 537: status at %g", got)
	}
	src := k.current().Src
	k.do("stop", nil)
	if got := k.positions.Saved(src); got != 537 {
		t.Errorf("it would resume from %d, the TV last at 537", got)
	}
}

func TestATVStoppedAfterAPauseInTheGraceIsntOver(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		for _, after := range []string{"seek", "resume"} {
			t.Run(kind+", "+after, func(t *testing.T) {
				k := newTable(t)
				tv := pausedInGrace(t, k, kind, after, 568) // the end is from 570
				tv.say = looked{state: "STOPPED"}           // from its own remote
				k.after(graceSeek)
				for range looksIdle {
					k.after(time.Second)
				}
				if k.state != "stopped" || k.index != 0 {
					t.Errorf("stopped as the TV was last at 568 of 600: %s, video %d", k.state, k.index+1)
				}
			})
		}
	}
}

// An LG paused from its own remote as its clock stands at 0:00 after a load: status holds where
// it had counted to, but where it is is the TV's 0:00.
func TestARemotePauseInAStandKeepsTheTVsPlace(t *testing.T) {
	for _, tc := range []struct {
		name   string
		starts float64 // where the video handed over starts, of 600 s
	}{{"kept", 535}, {"not over", 565}} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTable(t)
			tv := standIn(t, k)
			k.on.offset = tc.starts
			for range 10 {
				k.after(time.Second)
			}
			tv.say = looked{state: "PAUSED_PLAYBACK"}
			k.after(time.Second)
			if got := number(k.Status().State.Get("position")); k.state != "paused" || got < tc.starts+7 {
				t.Fatalf("paused from its remote: %s at %g", k.state, got)
			}
			tv.at = 1 // its clock comes on a little: that's where it is
			k.after(time.Second)
			src := k.current().Src
			if tc.name == "not over" {
				tv.say = looked{state: "STOPPED"}
				for range looksIdle {
					k.after(time.Second)
				}
				k.is("stopped", "Stopped on the TV")
			} else {
				k.do("stop", nil)
			}
			if got := k.positions.Saved(src); tc.name == "kept" && got != 536 {
				t.Errorf("the TV was at 536: it would resume from %d", got)
			}
		})
	}
}

// The same in a broadcast.
func TestABroadcastRemotePauseInAStandKeepsTheTVsPlace(t *testing.T) {
	for _, tc := range []struct {
		name   string
		starts float64
	}{{"kept", 535}, {"not over", 565}} {
		t.Run(tc.name, func(t *testing.T) {
			stand := time.Unix(1_800_000_000, 0)
			now := stand
			screen := &stage{say: looked{state: "PLAYING"}}
			g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {},
				formats: map[bool]*format{false: {}}, item: item{Src: "a.mp4"}, length: 600, seen: true,
				positions: &Positions{Path: filepath.Join(t.TempDir(), "positions.json")}, kept: func(err error) {
					if err != nil {
						t.Error(err)
					}
				}}
			m := &member{g: g, tv: tv{screen: screen}, kind: "lg", via: "dlna", state: "playing", on: memberOn{mode: "direct", offset: tc.starts, length: 600},
				pos: memberPosition{at: tc.starts, seen: stand, stand: stand}}
			g.members = []*member{m}
			look := func() { now = now.Add(time.Second); m.look() }
			for range 7 {
				look()
			}
			screen.say = looked{state: "PAUSED_PLAYBACK"}
			look()
			if got := m.shown(); m.state != "paused" || got != tc.starts+8 {
				t.Fatalf("paused from its remote: %s at %g", m.state, got)
			}
			screen.at = 1
			look()
			if tc.name == "kept" {
				g.savePosition()
				if got := g.positions.Saved("a.mp4"); got != 536 {
					t.Errorf("the TV was at 536: it would resume from %d", got)
				}
				return
			}
			screen.say = looked{state: "STOPPED"}
			for range looksIdle {
				look()
			}
			if m.state != "stopped" {
				t.Errorf("the TV was at 566 of 600: %s", m.state)
			}
		})
	}
}

// A broadcast's leader that plays on after a seek without saying where it is: status counts no
// further than its cap, but the others are taken to where it has played on to since.
func TestABroadcastGoesOnFromALeaderThatDoesntSayWhere(t *testing.T) {
	for _, tc := range []struct {
		name string
		cmd  []string
		then string // after those 30 s
		want string
	}{
		{"resync", []string{"resync"}, "", "seek 150"},
		{"a seek by so much", []string{"seek", "+10"}, "", "seek 160"},
		{"paused, then resync", []string{"resync"}, "paused", "seek 150"},
		{"paused, then a seek by so much", []string{"seek", "+10"}, "paused", "seek 160"},
		{"resumed, then resync", []string{"resync"}, "resumed", "seek 155"},
		{"resumed, then a seek by so much", []string{"seek", "+10"}, "resumed", "seek 165"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := wallSeeks(t, 120)
			w.put(func() { w.tvs["a"].unknown = true })
			for range 30 {
				w.pass(time.Second)
				w.lookedAt("a")
			}
			if tc.then != "" {
				w.do("pause", nil)
				w.states("a paused", "b paused")
			}
			if a := w.place("a"); a != 126 {
				t.Errorf("30 s after the seek to 120, with no position said: status at %d, not its cap's 126", a)
			}
			if tc.then == "resumed" {
				w.pass(graceSeek + time.Second)
				w.do("resume", nil)
				w.states("a playing", "b playing")
				w.pass(5 * time.Second)
			}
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

// A TV that joins late starts there too.
func TestABroadcastsLateTVJoinsALeaderThatDoesntSayWhere(t *testing.T) {
	for then, want := range map[string]string{"playing": "seek 130", "found while paused": "seek 130", "resumed": "seek 135"} {
		t.Run(then, func(t *testing.T) { lateTVJoins(t, then, want) })
	}
}

func lateTVJoins(t *testing.T, then, want string) {
	w, to := newWall(t, "a lg", "b dlna")
	w.tvs["b"].late = make(chan bool)
	w.do("play", to, w.film("a.mp4"))
	w.states("a playing")
	w.pass(graceLoad + time.Second)
	w.lookedAt("a")
	w.do("seek", nil, "100")
	w.until("the seek", func() bool { return w.place("a") == 100 })
	w.put(func() { w.tvs["a"].unknown = true })
	for range 30 {
		w.pass(time.Second)
		w.lookedAt("a")
	}
	if then != "playing" {
		w.do("pause", nil)
		w.states("a paused")
		w.pass(graceSeek + time.Second)
	}
	if then == "found while paused" { // it waits for the resume
		w.tvs["b"].late <- true
		w.until("b waiting", func() bool {
			return strings.Contains(py.Dumps(w.Status().State, true), "Waiting: the broadcast is paused")
		})
	}
	if then != "playing" {
		w.do("resume", nil)
		w.states("a playing")
	}
	if then == "resumed" {
		w.pass(5 * time.Second)
	}
	if then != "found while paused" {
		w.tvs["b"].late <- true
	}
	w.states("b playing")
	w.told("b", "load", want)
}

// Once the TV says where it is after such a pause, or is taken elsewhere, that's the place, and
// nothing status counted before is taken off it.
func TestThePlaceAfterAPauseInTheGraceIsTheTVsAgain(t *testing.T) {
	for _, tc := range []string{"it says where", "a seek"} {
		t.Run(tc, func(t *testing.T) {
			k := newTable(t)
			tv := pausedInGrace(t, k, "dlna", "seek", 400)
			want := 402
			if tc == "a seek" {
				k.do("seek", nil, "300")
				want = 300
			} else {
				tv.say, tv.at, tv.unknown = looked{state: "PAUSED_PLAYBACK"}, 402, false
				k.after(graceSeek + time.Second)
			}
			src := k.current().Src
			k.do("stop", nil)
			if got := k.positions.Saved(src); got != want {
				t.Errorf("it would resume from %d, want %d", got, want)
			}
		})
	}
}

// The same for where a broadcast's others are taken.
func TestABroadcastGoesByTheTVAgainAfterAPauseInTheGrace(t *testing.T) {
	for _, tc := range []string{"it says where", "a seek"} {
		t.Run(tc, func(t *testing.T) {
			w := wallSeeks(t, 120)
			w.put(func() { w.tvs["a"].unknown = true })
			for range 30 {
				w.pass(time.Second)
				w.lookedAt("a")
			}
			w.do("pause", nil)
			w.states("a paused", "b paused")
			want := "seek 133"
			if tc == "a seek" {
				w.do("seek", nil, "200")
				w.until("the seek", func() bool { return w.place("a") == 200 && w.place("b") == 200 })
				want = "seek 210"
			} else {
				w.put(func() { w.tvs["a"].at, w.tvs["a"].unknown = 123, false })
				w.pass(graceSeek + time.Second)
				w.lookedAt("a")
			}
			w.put(func() { w.tvs["b"].told = nil })
			w.do("seek", nil, "+10")
			w.until("b's seek", func() (done bool) {
				w.put(func() { done = len(w.tvs["b"].told) > 0 })
				return done
			})
			w.told("b", want)
		})
	}
}
