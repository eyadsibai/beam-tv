package caster

import (
	"fmt"
	"math"
	"testing"
	"time"
)

// stopper is a TV that pauses at once, and goes on so late after a resume: an LG from the whole second
// it says, as the real one did (16 resumes, 2026-12-22, 0 to 0.8 s late), others from where they were.
type stopper struct {
	lg     bool
	late   float64
	at     float64 // where it was at since
	since  float64 // from when it goes on, playing
	paused bool
	loads  float64 // until when an LG says it's loading, as it goes on
}

func (c *stopper) place(x float64) float64 {
	if c.paused {
		return c.at
	}
	return c.at + max(0, x-c.since)
}

func (c *stopper) says(x float64) (string, float64) {
	state := "PLAYING"
	if c.paused {
		state = "PAUSED_PLAYBACK"
	} else if x < c.loads {
		state = "TRANSITIONING"
	}
	return state, math.Floor(c.place(x) + 1e-9)
}

func (c *stopper) pause(x float64) { c.at, c.paused = c.place(x), true }

func (c *stopper) resume(x float64) {
	if c.lg {
		c.at, c.loads = math.Floor(c.at+1e-9), x+1
	}
	c.since, c.paused = x+c.late, false
}

// Paused and resumed time after time, status keeps by a TV that goes on late, or from further back:
// it never goes back, and each pause ends on the TV's second or the one after. What it's ahead by
// doesn't add up (#666).
func TestPausesAndResumesDontTakeStatusAhead(t *testing.T) {
	for _, f := range followers {
		for _, kind := range []string{"lg", "dlna"} {
			for _, late := range []float64{0, 0.3, 0.8} {
				t.Run(fmt.Sprintf("%s, %s, %g s late", f.name, kind, late), func(t *testing.T) {
					for _, plays := range []float64{0.7, 1.4, 2.6, 4.3, 5.1, 6, 7.3, 9} {
						for _, stands := range []float64{0.3, 1.3, 5.6} {
							if stands < 1 && (kind != "lg" || late > 0) {
								continue // with no look at it paused, where it is can't be told
							}
							for tenth := range 10 {
								resumes(t, f.at, kind, late, plays, stands, 0.06+float64(tenth)/10)
							}
						}
					}
				})
			}
		}
	}
}

// resumes plays for so long and pauses for so long, six times, looking each second from first.
func resumes(t *testing.T, at func(*testing.T, string, float64, float64, said) follower, kind string, late, plays, stands, first float64) {
	t.Helper()
	const step = 0.02
	tv := &stopper{lg: kind == "lg", at: 100, late: late}
	f := at(t, kind, 300, 100, tv.says)
	x, next, last, off, most, trace := 0.0, first, 100.0, 0.0, 0.0, ""
	pass := func(d float64) {
		for end := x + d; x < end; {
			x += step
			f.pass(time.Duration(step * float64(time.Second)))
			if x >= next {
				f.look()
				next++
			}
			_, its := tv.says(x)
			got := f.shows()
			if got != last {
				trace += fmt.Sprintf(" %.2f:%g(%g)", x, got, its)
			}
			if got < last {
				t.Fatalf("plays %g s, stands %g, looks from %.2f: back from %g to %g, the TV at %g:%s", plays, stands, first, last, got, its, trace)
			}
			if math.Abs(got-its) > 1 {
				off += step
			}
			last = got
		}
		most, off = max(most, off), 0
	}
	pass(8)
	most = 0
	for i := range 6 {
		tv.pause(x)
		f.do("pause")
		trace += fmt.Sprintf(" [%.2f pause]", x)
		pass(stands)
		if ahead := f.shows() - math.Floor(tv.at+1e-9); stands > graceSeek.Seconds()+1 && (ahead < 0 || ahead > 1) {
			t.Fatalf("plays %g s, stands %g, looks from %.2f: pause %d ends %g ahead:%s", plays, stands, first, i+1, ahead, trace)
		}
		tv.resume(x)
		f.do("resume")
		trace += fmt.Sprintf(" [%.2f resume]", x)
		pass(plays)
	}
	if most > 1 {
		t.Errorf("plays %g s, stands %g, looks from %.2f: over a second off for %.2f s:%s", plays, stands, first, most, trace)
	}
}

// Resumed, a TV goes on from where it said it was paused, though that's a second behind where
// status thought; and it's believed as soon as it's seen to run from there, from its own remote's
// pause too.
func TestAResumeGoesByWhereTheTVWasPaused(t *testing.T) {
	for _, kind := range asOne {
		for _, remote := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, on its own remote: %t", kind.name, remote), func(t *testing.T) {
				f := kind.at(t, false)
				for range 9 {
					f.act("plays")
				}
				f.pass(600 * time.Millisecond)
				if !remote {
					f.do("pause", 0)
				}
				f.tv.say.state = "PAUSED_PLAYBACK"
				f.tv.at--
				f.look()
				f.do("resume", 0)
				_, commands := f.at()
				if kind.name == "queue" { // a relative seek there goes from what status shows
					commands = f.sure()
				}
				if f.sure() != f.tv.at || commands != f.tv.at {
					t.Errorf("resumed: what's kept goes by %g, commands by %g; the TV at %g", f.sure(), commands, f.tv.at)
				}
				f.tv.say.state = "PLAYING"
				f.look()
				f.tv.at++
				f.look()
				if got, _ := f.at(); f.sure() != f.tv.at || got < f.tv.at || got >= f.tv.at+2 {
					t.Errorf("2 s on: at %g, what's kept at %g; the TV at %g", got, f.sure(), f.tv.at)
				}
			})
		}
	}
}

// A TV that didn't answer for a while may be further on than status when beam pauses it. Paused,
// status doesn't leap there in the grace; but resumed then, the TV goes on from where it said it
// was, and that's kept, not a place that only status came to (#666).
func TestAResumeKeepsNoPlaceTheTVNeverSaid(t *testing.T) {
	for _, kind := range asOne {
		for _, on := range []float64{10, 50} { // as it played on, or was taken on by its own remote
			t.Run(fmt.Sprintf("%s, %g s on", kind.name, on), func(t *testing.T) {
				f := kind.at(t, false)
				for range 9 {
					f.act("plays")
				}
				for range 10 {
					f.act("no answer")
				}
				f.do("pause", 0)
				f.tv.say.state = "PAUSED_PLAYBACK"
				f.tv.at += on
				f.look()
				f.do("resume", 0)
				if got, _ := f.at(); f.sure() != f.tv.at || got != f.tv.at {
					t.Errorf("resumed: at %g, what's kept at %g; the TV at %g", got, f.sure(), f.tv.at)
				}
				f.tv.say.state = "PLAYING"
				for range 3 {
					f.tv.at++
					f.look()
					if got, _ := f.at(); f.sure() != f.tv.at || got < f.tv.at || got >= f.tv.at+2 {
						t.Errorf("it runs: at %g, what's kept at %g; the TV at %g", got, f.sure(), f.tv.at)
					}
				}
			})
		}
	}
}

// Where it says it's paused just after a seek back may be from before the seek, though it was
// believed at once in the pause before that: a resume doesn't go on from there (#666).
func TestAResumeAfterASeekIsntFromTheOldPlace(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			for range 9 {
				f.act("plays")
			}
			f.act("pause")
			f.do("resume", 0)
			old := f.tv.at
			f.do("seek", old-30)
			f.do("pause", 0)
			f.tv.say.state, f.tv.at = "PAUSED_PLAYBACK", old
			f.look()
			f.do("resume", 0)
			if got, _ := f.at(); f.sure() != old-30 || got < old-30 || got > old-28 {
				t.Errorf("resumed: at %g, what's kept at %g; it was taken from %g to %g", got, f.sure(), old, old-30)
			}
		})
	}
}

// An LG goes on from the start of its second: a place inside one that beam asked for, or counted
// to, isn't where it was paused, as only what it says then is (#666).
func TestGoesOnFrom(t *testing.T) {
	for _, c := range []struct {
		shown, tv float64
		said, lg  bool
		at        float64
		behind    bool
	}{
		{1035.4, 1035.4, false, true, 1035, false},
		{1035.4, 1035.4, false, false, 1035.4, false},
		{1005.4, 1010, true, true, 1010, false},
		{1005.4, 1010, true, false, 1010, false},
		{1006.4, 1005, true, true, 1006, true},
	} {
		if at, behind := goesOnFrom(c.shown, c.tv, c.said, c.lg); at != c.at || behind != c.behind {
			t.Errorf("goesOnFrom(%g, %g, %t, %t) = %g, %t", c.shown, c.tv, c.said, c.lg, at, behind)
		}
	}
}

// Where a TV said it was paused is of no account in a later pause, in which it doesn't say.
func TestALaterPauseForgetsWhereTheTVWasPaused(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			for range 9 {
				f.act("plays")
			}
			f.do("pause", 0)
			f.tv.say.state = "PAUSED_PLAYBACK"
			f.look()
			f.do("resume", 0)
			for range 9 {
				f.act("plays")
			}
			f.tv.say.state, f.tv.unknown = "PAUSED_PLAYBACK", true
			f.look()
			if f.doing() != "paused" {
				t.Fatal("it's", f.doing())
			}
			f.do("resume", 0)
			if got, _ := f.at(); f.sure() != f.tv.at || got < f.tv.at || got >= f.tv.at+2 {
				t.Errorf("at %g, what's kept at %g; the TV at %g", got, f.sure(), f.tv.at)
			}
		})
	}
}

// A Cast device says where it is to the millisecond, and goes on from there.
func TestACastDeviceGoesOnFromItsPlace(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			f.cast()
			f.tv.at = 500.7
			f.look()
			f.do("pause", 0)
			f.tv.say.state = "PAUSED_PLAYBACK"
			f.look()
			f.do("resume", 0)
			if _, got := f.at(); math.Abs(got-500.7) > 1e-6 || math.Abs(f.sure()-500.7) > 1e-6 {
				t.Errorf("at %g, what's kept at %g, the device at 500.7", got, f.sure())
			}
		})
	}
}
