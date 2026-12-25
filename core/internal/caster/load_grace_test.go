package caster

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"
)

// loadedTV is a TV in a broadcast that was just given a video of 600 s, looked at once a second.
type loadedTV struct {
	*member
	t       *testing.T
	screen  *stage
	at      time.Time
	fetched func() // a second's worth of the video
}

func loadsInABroadcast(t *testing.T, kind string) *loadedTV {
	t.Helper()
	via := "dlna"
	if kind == "chromecast" {
		via = kind
	}
	l := &loadedTV{t: t, screen: &stage{say: looked{state: "TRANSITIONING"}, length: 600}, at: time.Unix(1_800_000_000, 0)}
	g := &broadcast{now: func() time.Time { return l.at }, ctx: context.Background(), changed: func() {},
		server: &Server{}, formats: map[bool]*format{false: {}, true: {}}, item: item{Src: "a.mp4"}, length: 600, seen: true,
		positions: &Positions{Path: filepath.Join(t.TempDir(), "positions.json")}, kept: func(err error) {
			if err != nil {
				t.Error(err)
			}
		}}
	l.member = &member{g: g, name: "a", tv: tv{screen: l.screen}, kind: kind, via: via, on: memberOn{mode: "direct", length: 600}, pos: memberPosition{seen: l.at}}
	g.members = []*member{l.member}
	l.starting()
	return l
}

// says has a second go by, and the TV looked at then say this.
func (l *loadedTV) says(state string, at float64) {
	l.at = l.at.Add(time.Second)
	if l.fetched != nil {
		l.fetched()
	}
	l.screen.say, l.screen.at = looked{state: state}, at
	l.look()
}

func (l *loadedTV) is(when, state string, want float64) {
	l.t.Helper()
	if got := math.Floor(l.shown()); l.state != state || got != want {
		l.t.Errorf("%s: %s at %g, want %s at %g", when, l.state, got, state, want)
	}
}

// In the 8 s after a load, a broadcast's TV is followed once its clock is seen to run near the new
// video's start, as the queue's is (#719).
func TestABroadcastFollowsTheClockInTheLoadGrace(t *testing.T) {
	for _, kind := range []string{"lg", "dlna", "chromecast"} {
		t.Run(kind, func(t *testing.T) {
			l := loadsInABroadcast(t, kind)
			l.says("TRANSITIONING", 0)
			l.says("PLAYING", 0)
			for at := 1.0; at <= 9; at++ {
				l.says("PLAYING", at)
				l.is("its clock runs", "playing", at)
				if got := l.sure(); got != at {
					t.Errorf("the TV at %g: it would resume from %g", at, got)
				}
			}
		})
	}
}

// The clock of the video before isn't the new one's, whatever the TV says it's doing (#719).
func TestABroadcastsLoadGraceRejectsThePreviousVideosClock(t *testing.T) {
	for _, state := range []string{"PLAYING", "TRANSITIONING"} {
		t.Run(state, func(t *testing.T) {
			l := loadsInABroadcast(t, "dlna")
			l.says("PLAYING", 300)
			for at := 301.0; at <= 303; at++ {
				l.says(state, at)
				l.is("the old clock", "playing", 0)
			}
			l.says("PLAYING", 0)
			l.is("the new clock's first", "playing", 0)
			l.says("PLAYING", 1)
			l.is("the new clock runs", "playing", 1)
		})
	}
}

// The real LG said LG_TRANSITIONING 3 s into a video it had just loaded, its clock at 0:03 for 5 s,
// then 0:08 (2026-12-22): it plays on, and status with it, in a broadcast too. Another TV's stands,
// a second on at most (#664, #719, #753).
func TestABroadcastLGsRunOnInTheLoadGrace(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		t.Run(kind, func(t *testing.T) {
			l := loadsInABroadcast(t, kind)
			l.says("PLAYING", 0)
			l.says("LG_TRANSITIONING", 0)
			for at := 0.0; at <= 3; at++ {
				l.says("PLAYING", at)
			}
			if !l.at.Before(l.heard.graceEnd) {
				t.Fatal("the load's grace is over")
			}
			for s := 1.0; s <= 5; s++ {
				l.says("LG_TRANSITIONING", 3)
				want := 4.0
				if kind == "lg" {
					want = 3 + s
				}
				l.is("its clock stands at 0:03", "playing", want)
				if got := l.sure(); got != 3 {
					t.Errorf("the TV at 3: it would resume from %g", got)
				}
			}
			l.says("PLAYING", 8)
			l.is("its clock moves again", "playing", 8)
		})
	}
}

// Followed, its clock doesn't end the grace: a stop or a pause may still be the video before's, and
// a clock that says nothing, or far more than can have played, isn't gone by (#719): status, a second
// on from the TV's last word by then, stays there (#753).
func TestABroadcastsLoadGraceStillDoubtsTheTV(t *testing.T) {
	for _, tc := range []struct {
		state   string
		at      float64
		unknown bool
	}{{"STOPPED", 0, false}, {"NO_MEDIA_PRESENT", 0, false}, {"PAUSED_PLAYBACK", 300, false}, {"PAUSED_PLAYBACK", 2, false}, {"PLAYING", 300, false}, {"PLAYING", 0, true}} {
		t.Run(tc.state, func(t *testing.T) {
			l := loadsInABroadcast(t, "dlna")
			l.says("PLAYING", 0)
			l.says("PLAYING", 1)
			l.says("PLAYING", 2)
			l.screen.unknown = tc.unknown
			for range looksIdle + 1 {
				l.says(tc.state, tc.at)
				l.is("in the grace", "playing", 3)
				if got := l.sure(); math.Abs(got-2) > 1e-6 {
					t.Errorf("the TV at 2: it would resume from %g", got)
				}
			}
			l.screen.unknown = false
			l.says("PLAYING", 7)
			l.is("its clock again", "playing", 7)
		})
	}
}

// A clock near the start that stands since the load may still be the video before's, and so may the
// length the TV gives; and a conversion's clock isn't said to have stopped (#719).
func TestABroadcastsLoadGraceTakesOnlyTheClock(t *testing.T) {
	t.Run("a clock that stands", func(t *testing.T) {
		l := loadsInABroadcast(t, "dlna")
		l.screen.unknown = true
		l.says("PLAYING", 0)
		l.says("PLAYING", 0)
		l.screen.unknown = false
		for range 3 {
			l.says("PLAYING", 3)
			l.is("it stands", "playing", 0)
			l.screen.unknown = true
			l.says("PLAYING", 0)
			l.is("it doesn't say", "playing", 0)
			l.screen.unknown = false
		}
	})
	t.Run("the length", func(t *testing.T) {
		l := loadsInABroadcast(t, "dlna")
		l.screen.length = 90
		for at := range 5 {
			l.says("PLAYING", float64(at))
		}
		l.is("its clock runs", "playing", 4)
		if l.on.length != 600 {
			t.Errorf("the video is %g s long, want 600", l.on.length)
		}
	})
	t.Run("a conversion's clock", func(t *testing.T) {
		l := convertsInABroadcast(t, "dlna")
		l.says("PLAYING", 0)
		want := 1.0
		for l.at.Add(time.Second).Before(l.heard.graceEnd) {
			l.says("PLAYING", 1)
			if l.is("it stands", "playing", want); l.sure() != 1 {
				t.Errorf("the TV at 1: it would resume from %g", l.sure())
			}
			want = 2 // a second on, and no further
			if l.heard.stuck {
				t.Fatal("in the grace, its clock is said to have stopped")
			}
		}
	})
}

// convertsInABroadcast is a TV that was just given a conversion again, which it still fetches from before.
func convertsInABroadcast(t *testing.T, kind string) *loadedTV {
	l := loadsInABroadcast(t, kind)
	fetch := &Fetch{First: l.at.Add(-time.Minute), Last: l.at, Bytes: 1}
	l.on.mode, l.device.ips = "stream", []string{flowFixtureIP}
	l.g.formats[false] = &format{sent: &Sent{fetches: map[string]*Fetch{flowFixtureIP: fetch}}}
	l.fetched = func() { fetch.Last, fetch.Bytes = l.at, fetch.Bytes+1024 }
	return l
}

// A conversion that plays though the LG says it's loading goes by the time. Its clock is followed
// once that runs, in the grace too, as for the queue's (#719).
func TestABroadcastsConversionGoesByItsClockInTheLoadGrace(t *testing.T) {
	l := convertsInABroadcast(t, "lg")
	for range 3 {
		l.says("LG_TRANSITIONING", 0)
	}
	if l.state != "playing" || !l.heard.stuck {
		t.Fatalf("%s, by the time: %t", l.state, l.heard.stuck)
	}
	for at := 1.0; at <= 3; at++ {
		l.says("PLAYING", at)
	}
	if l.is("its clock runs", "playing", 3); l.heard.stuck || l.at.After(l.heard.graceEnd) {
		t.Errorf("by the time: %t, %s after the grace's end", l.heard.stuck, l.at.Sub(l.heard.graceEnd))
	}
}

// A seek or a resume from beam has a grace of its own, long after a load too: what the TV's clock
// says then is from before it (#719).
func TestACommandEndsABroadcastsLoadGrace(t *testing.T) {
	playing := func(t *testing.T) *loadedTV {
		l := loadsInABroadcast(t, "dlna")
		l.says("PLAYING", 0)
		l.says("PLAYING", 1)
		l.says("PLAYING", 2)
		return l
	}
	t.Run("a seek", func(t *testing.T) {
		l := playing(t)
		l.g.from, l.order.jump = 100, true
		if err := l.catchUp(); err != nil {
			t.Fatal(err)
		}
		for s := 1.0; s <= 3; s++ {
			l.says("TRANSITIONING", 2)
			l.is("loading, still at the old place", "playing", 100+s)
		}
	})
	t.Run("a short seek back", func(t *testing.T) {
		l := playing(t)
		for at := 3.0; at <= 6; at++ {
			l.says("PLAYING", at)
		}
		l.g.from, l.order.jump = 2, true
		if err := l.catchUp(); err != nil {
			t.Fatal(err)
		}
		for s := 1.0; s <= 2; s++ {
			l.says("TRANSITIONING", 6)
			l.is("loading, still at the old place", "playing", 2+s)
		}
	})
	t.Run("a pause", func(t *testing.T) {
		l := playing(t)
		l.g.paused, l.g.pauses = true, l.g.pauses+1
		if err := l.catchUp(); err != nil {
			t.Fatal(err)
		}
		for at := 3.0; at <= 4; at++ {
			l.says("PLAYING", at)
			l.is("not paused yet", "paused", 2)
		}
	})
	t.Run("a resume of a pause on its own remote", func(t *testing.T) {
		l := playing(t)
		for at := 3.0; at <= 9; at++ {
			l.says("PLAYING", at)
		}
		l.says("PAUSED_PLAYBACK", 9)
		if l.is("on its own remote, within the second", "paused", 10); l.sure() != 9 {
			t.Errorf("the TV at 9: it would resume from %g", l.sure())
		}
		l.g.paused, l.g.pauses = true, l.g.pauses+1
		if err := l.catchUp(); err != nil {
			t.Fatal(err)
		}
		l.g.paused, l.g.pauses = false, l.g.pauses+1
		if err := l.catchUp(); err != nil {
			t.Fatal(err)
		}
		for s := 1.0; s <= 2; s++ {
			l.says("TRANSITIONING", 9)
			l.is("loading, still where it was paused", "playing", 9+s)
		}
	})
	t.Run("the seek to where it starts", func(t *testing.T) {
		l := loadsInABroadcast(t, "dlna")
		l.asked.pending, l.member.pos.at = 300, 300
		l.says("PLAYING", 0)
		for at := 304.0; at <= 306; at++ {
			l.says("TRANSITIONING", at)
			l.is("where the same video was before", "playing", 300)
		}
	})
	t.Run("a pause and a resume", func(t *testing.T) {
		l := playing(t)
		for _, l.g.paused = range []bool{true, false} {
			l.g.pauses++
			if err := l.catchUp(); err != nil {
				t.Fatal(err)
			}
		}
		for s := 1.0; s <= 2; s++ {
			l.says("TRANSITIONING", 2)
			l.is("loading, still where it was paused", "playing", 2+s)
		}
	})
}

// A TV whose clock stands still as it fetches on goes by the stream from then: status's own count
// since the clock last moved isn't put on top of that, however slow the TV is to answer (#753).
func TestABroadcastsStreamTakesOverFromTheCount(t *testing.T) {
	l := convertsInABroadcast(t, "dlna")
	for at := 0.0; at <= 9; at++ {
		l.says("PLAYING", at)
	}
	l.at = l.at.Add(5 * time.Second)
	l.says("PLAYING", 9)
	if l.is("its clock stands", "playing", 15); !l.heard.stuck || l.sure() != 15 {
		t.Fatalf("by the stream: %t, what's kept at %g", l.heard.stuck, l.sure())
	}
	l.at = l.at.Add(time.Second)
	l.is("a second on, no look", "playing", 15)
}
