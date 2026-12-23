package caster

import (
	"context"
	"testing"
	"time"
)

// These hold where in a look things are read, and what a load and a seek end: small things that only
// a comparison with the code before the split had held (#613).

// A look that finds an LG's clock a little behind the run-on isn't the first its clock stood at: the
// stream takes over 5 s after the look after it.
func TestAStandAfterARunOnStartsALookLater(t *testing.T) {
	f := playerAt(t, true)
	looks := func(what string, times int) {
		f.tv.say.state = what
		for range times {
			f.look()
		}
	}
	for range 3 {
		f.tv.at++
		looks("PLAYING", 1)
	}
	looks("LG_TRANSITIONING", 4)
	f.tv.at++
	looks("PLAYING", 1)
	if _, held, _ := f.counts(); !held {
		t.Fatal("status doesn't hold where the run-on came to")
	}
	looks("PLAYING", 5)
	if status, _ := f.at(); status != 508 {
		t.Errorf("5 s on: status at %g, want it held at 508", status)
	}
	looks("PLAYING", 1)
	if status, _ := f.at(); status != 509 {
		t.Errorf("6 s on, going by the stream: status at %g, want 509", status)
	}
}

// Where it is is kept each 10 s, by the time a TV has said it, however long that took it.
func TestThePlaceIsKeptByWhenTheTVHadSaidIt(t *testing.T) {
	k := newTable(t)
	film := k.film("a.mp4")
	tv := k.plays(on("192.0.2.1"), film)
	for at := 100.0; k.positions.Saved(film) < 100; at++ {
		if at > 130 {
			t.Fatal("no place was kept")
		}
		tv.at = at
		k.after(time.Second)
	}
	was := k.positions.Saved(film)
	for range 8 {
		tv.at++
		k.after(time.Second)
	}
	if got := k.positions.Saved(film); got != was {
		t.Fatalf("8 s after it was kept, at %d, it was again, at %d", was, got)
	}
	tv.at, tv.slow = tv.at+3, 3*time.Second
	k.after(time.Second)
	if got := k.positions.Saved(film); got != int(tv.at) {
		t.Errorf("12 s after it was kept, 3 of them for the TV to answer: %d is kept, want %g", got, tv.at)
	}
}

// loadingStage is a TV that's asked about while it takes a video.
type loadingStage struct {
	*stage
	loads func()
}

func (s loadingStage) load(v handed) error { s.loads(); return s.stage.load(v) }

// playing is a TV in a broadcast that plays a file, and the broadcast's time.
func playing(kind string) (m *member, screen *stage, now *time.Time) {
	now = new(time.Time)
	*now = time.Unix(1_800_000_000, 0)
	screen = &stage{say: looked{state: "PLAYING"}, at: 500}
	g := &broadcast{now: func() time.Time { return *now }, ctx: context.Background(), changed: func() {}, server: &Server{},
		formats: map[bool]*format{false: {video: &prepared{file: "a.mp4", length: 7200}, sent: &Sent{}}}}
	m = &member{g: g, tv: tv{screen: screen}, kind: kind, via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 7200},
		pos: memberPosition{at: 500, seen: *now}}
	return m, screen, now
}

// A TV that's handed the video to start elsewhere is said to be there, though status was counting on
// slowly, for the TV to catch up, as it was.
func TestASlowCountEndsAsATVIsHandedTheVideoAnew(t *testing.T) {
	m, screen, now := playing("dlna")
	m.do(func() { m.ease(500, 501, *now, true) })
	asked := false
	m.tv.screen = loadingStage{screen, func() {
		*now, asked = now.Add(3*time.Second), true
		m.do(func() {
			if got := m.shown(); got != 100 {
				t.Errorf("3 s into the load it's at %g, want 100", got)
			}
		})
	}}
	m.g.from = 100
	if err := m.load(false); err != nil || !asked {
		t.Fatal(err, asked)
	}
}

// A resume's count is over once the TV is given another place to start from: when it plays there, it's
// there, not some seconds on.
func TestAResumesCountEndsWithALoad(t *testing.T) {
	m, screen, now := playing("dlna")
	m.do(func() { m.pos.goesOn = *now })
	*now = now.Add(time.Second)
	m.g.from = 100
	if err := m.load(false); err != nil {
		t.Fatal(err)
	}
	m.set("starting", "Starting on the TV…")
	*now = now.Add(2 * time.Second)
	if got := m.pos.goesOn; !got.IsZero() {
		t.Error("as it starts, the resume's count goes on")
	}
	screen.say.state = "PLAYING"
	m.look()
	if got := m.shown(); m.state != "playing" || got != 100 {
		t.Errorf("%s at %g, want playing at 100", m.state, got)
	}
}

// In a conversion, an LG's stand counts on by itself, though a look got no answer and the clock has
// stood for 5 s since: the stream's reads would set status back.
func TestAStandInAStreamGoesOnPastALookWithNoAnswer(t *testing.T) {
	f := playerAt(t, true)
	f.stand()
	f.pass(-7 * time.Second) // it has only begun
	for s := 1.0; s <= 8; s++ {
		f.tv.say.state = map[bool]string{true: "?", false: "PLAYING"}[s == 2]
		f.look()
		if status, _ := f.at(); s != 2 && status != s {
			t.Errorf("%g s after the LG said PLAYING, at 0:00 as it fetches: at %g", s, status)
		}
	}
}
