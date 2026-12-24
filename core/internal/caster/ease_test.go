package caster

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"
)

// easing has an LG a second or more behind status, which counts on slowly until the TV is there: its
// clock ran on late after a seek to 600.
func easing(t *testing.T, f followed, late time.Duration) {
	t.Helper()
	for range 9 {
		f.act("plays")
	}
	f.do("seek", 600)
	f.pass(late)
	f.tv.at = 600
	f.look()
	f.look()
	f.tv.at++
	f.look()
	if at, _ := f.at(); f.sure() != 601 || at < 602 {
		t.Fatalf("at %g, the TV at %g: it isn't a second ahead", at, f.sure())
	}
}

// told is what clients are told at this moment: the queue's status counts on between looks.
func told(name string, f followed) float64 {
	status, commands := f.at()
	if name == "queue" {
		return commands
	}
	return status
}

// A look that doesn't say where the TV is stops the slow count too: its clock may have stopped. If it
// has, a broadcast goes back a second at most; the queue goes to the TV's own (#666).
func TestALookWithNoPlaceStopsTheSlowCount(t *testing.T) {
	for _, kind := range asOne {
		for _, what := range []string{"unknown", "no answer"} {
			t.Run(kind.name+", "+what, func(t *testing.T) {
				f := kind.at(t, false)
				easing(t, f, 300*time.Millisecond)
				f.act(what)
				before := told(kind.name, f)
				for range 2 {
					f.pass(700 * time.Millisecond)
					if at := told(kind.name, f); at != before || f.sure() != 601 {
						t.Errorf("from %g to %g, what's kept at %g; the TV hasn't said more than 601", before, at, f.sure())
					}
				}
				f.act("stands")
				want := map[string]float64{"queue": 601, "broadcast": 602}[kind.name]
				if at := told(kind.name, f); math.Floor(at) != want {
					t.Errorf("its clock stopped at 601: from %g to %g, want %g", before, at, want)
				}
			})
		}
	}
}

// Soon after a seek the count goes on through a look with no answer, the slow one too (#645, #666).
func TestASeeksSlowCountGoesOnUnanswered(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			for range 9 {
				f.act("plays")
			}
			f.do("seek", 600)
			f.tv.at = 600
			f.look()
			f.look()
			before := told(kind.name, f)
			f.act("no answer")
			if at := told(kind.name, f); before != 601.5 || math.Abs(at-602.2) > 1e-6 {
				t.Errorf("from %g to %g in a second, want 601.5 to 602.2", before, at)
			}
			f.pass(500 * time.Millisecond)
			if at := told(kind.name, f); math.Abs(at-602.55) > 1e-6 {
				t.Errorf("half a second after no answer: at %g, want 602.55", at)
			}
		})
	}
}

// Status ahead of an LG that then says it's loading as it plays on doesn't go back, and counts no
// further than 5 s on from what the LG said; paused then it stays there (#664, #666).
func TestAnLGsRunOnDoesntTakeTheSlowCountBack(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			for tenths := range 80 {
				late, wait := time.Duration(tenths/10)*100*time.Millisecond, time.Duration(tenths%10)*100*time.Millisecond
				f := kind.at(t, false)
				easing(t, f, late)
				last := told(kind.name, f)
				goes := func(when string) {
					t.Helper()
					at := told(kind.name, f)
					if at = math.Floor(at + 1e-6); at < last || at > 606 {
						t.Errorf("%s late, a look %s later: %s: from %g to %g", late, wait, when, last, at)
					}
					last = at
					if f.sure() != 601 {
						t.Errorf("%s: what's kept is at %g, the TV at 601", when, f.sure())
					}
				}
				last = math.Floor(last)
				f.pass(wait)
				goes("before")
				from := told(kind.name, f) + easePace // come to by the look a second on
				counts := func(played time.Duration) {
					t.Helper()
					want := max(min(from, 603.99), min(606, 601+(wait+played).Seconds()))
					if at := told(kind.name, f); math.Abs(at-want) > 0.02 {
						t.Errorf("%s late, a look %s later: %s on: at %g, want %g", late, wait, played, at, want)
					}
				}
				f.tv.say.state = "LG_TRANSITIONING"
				for s := range 8 {
					f.look()
					if goes(fmt.Sprintf("loading, look %d", s+1)); s == 0 && !ranOn(f) {
						t.Errorf("%s late, a look %s later: it doesn't count on", late, wait)
					}
					if tenths%3 == 0 { // it runs again, at another look soon after
						f.pass(-800 * time.Millisecond)
						if tenths%2 == 0 {
							f.act("plays")
						} else { // or it's paused on its own remote, not saying where
							f.tv.say.state, f.tv.unknown = "PAUSED_PLAYBACK", true
							f.look()
						}
						if at := math.Floor(told(kind.name, f) + 1e-6); at < last {
							t.Errorf("%s late, a look %s later: it ends: from %g to %g", late, wait, last, at)
						}
						break
					}
					counts(time.Duration(s)*1400*time.Millisecond + time.Second)
					f.pass(400 * time.Millisecond)
					counts(time.Duration(s+1) * 1400 * time.Millisecond)
					goes(fmt.Sprintf("after loading look %d", s+1))
				}
				if tenths%3 == 0 {
					continue
				}
				if tenths%2 == 0 {
					f.do("pause", 0)
					goes("paused")
				}
				if last != 606 {
					t.Errorf("%s late, a look %s later: it came to %g, want 606", late, wait, last)
				}
			}
		})
	}
}

func ranOn(f followed) bool { midRun, _, _ := f.counts(); return midRun }

// A conversion that starts elsewhere has nothing of the slow count before it, as an LG's clock stands
// at 0:00 after the load too (#636, #666).
func TestALoadEndsTheSlowCount(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	screen := &stage{say: looked{state: "PLAYING"}, at: 101, length: 7200}
	convert := &Conversion{}
	g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {}, from: 50, server: &Server{},
		formats: map[bool]*format{false: {sent: &Sent{Convert: convert}, video: &prepared{length: 7200, convert: convert}}}}
	m := &member{g: g, tv: tv{screen: screen}, kind: "lg", via: "dlna", state: "playing", on: memberOn{mode: "stream", length: 7200}, pos: memberPosition{at: 101, seen: now}}
	m.ease(101, 102.2, now, true)
	if err := m.load(false); err != nil {
		t.Fatal(err)
	}
	looks := func(state string) {
		now = now.Add(time.Second)
		screen.say, screen.at = looked{state: state}, 0
		m.look()
	}
	for i := 0; i < 6 && m.state == "starting"; i++ {
		looks("PLAYING")
	}
	if m.state != "playing" || m.pos.stand.IsZero() {
		t.Fatalf("%s, its clock standing: %t", m.state, !m.pos.stand.IsZero())
	}
	if want := 50 + now.Sub(m.pos.stand).Seconds(); m.shown() != want {
		t.Errorf("at %g, want %g", m.shown(), want)
	}
}
