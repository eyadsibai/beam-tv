package caster

import (
	"fmt"
	"math"
	"testing"
	"time"
)

// keyframed is a TV that takes a seek to `to` to the keyframe before, at `at`: it says `to` until it's
// there, so long after, and goes on from there. The real LG did, 2026-12-23: seek 35, and it went on
// from 30 (#781).
func keyframed(to, at, there float64) said {
	return func(x float64) (string, float64) {
		if x < there {
			return "PLAYING", to
		}
		return "PLAYING", at + math.Floor(x-there+1e-9)
	}
}

// Status goes to where a seek landed once the TV has counted on from there: back once, within 2.5 s,
// however the looks fall; and from then on it's where the TV is. What's kept goes by the TV too.
func TestStatusGoesToTheKeyframeASeekLandedOn(t *testing.T) {
	for _, f := range followers {
		for _, s := range []struct {
			name               string
			kind               string
			was, to, at, there float64
			back               int
		}{
			{"as the real LG", "lg", 136, 35, 30, 0.75, 1},
			{"at once", "dlna", 136, 35, 30, 0, 1},
			{"forward", "lg", 12, 117, 110, 0.75, 1},
			{"a second before", "lg", 136, 31, 30, 0.75, 0},            // it waits for the TV there
			{"past the old place by little", "lg", 29, 35, 30, 1.6, 1}, // 30 is the old place's too, but it has said 35
		} {
			t.Run(f.name+", "+s.name, func(t *testing.T) {
				for tenth := range 10 {
					says := keyframed(s.to, s.at, s.there)
					a := f.at(t, s.kind, s.was, s.to, says)
					last, back, came := a.shows(), 0, 0.0
					next, trace := 0.06+float64(tenth)/10, ""
					for x := 0.02; x < 9; x += 0.02 {
						a.pass(20 * time.Millisecond)
						if x >= next {
							a.look()
							next++
						}
						_, tv := says(x)
						got := a.shows()
						if got != last {
							trace += fmt.Sprintf(" %.2f:%g(%g)", x, got, tv)
						}
						if got < last {
							back, came = back+1, x
						}
						last = got
						if x > s.there+2.5 && math.Abs(got-tv) > 1 {
							t.Errorf("first look at %.2f: at %.2f it's at %g, the TV at %g:%s", 0.06+float64(tenth)/10, x, got, tv, trace)
							break
						}
					}
					if back != s.back || came > s.there+2.5 {
						t.Errorf("first look at %.2f: it went back %d times, last at %.2f:%s", 0.06+float64(tenth)/10, back, came, trace)
					}
					if a.sure() != a.said() {
						t.Errorf("what's kept goes by %g, the TV at %g", a.sure(), a.said())
					}
				}
			})
		}
	}
}

// One earlier second isn't where it landed, nor is one too far back for a keyframe, nor the old place
// playing on: status counts on from the target until the grace is over.
func TestAnEarlierSecondIsntWhereASeekLanded(t *testing.T) {
	for i, f := range followers {
		t.Run(f.name, func(t *testing.T) {
			a := seekTo100(t, i, "dlna")
			a.finds(time.Second, finding{"PLAYING", 95, false})
			a.finds(time.Second, finding{"PLAYING", 95, false})
			a.is("it stands there", 102, 100)
			a.finds(500*time.Millisecond, finding{"PLAYING", 102, false})
			a.is("and it's there after all", 102, 102)

			a = seekTo100(t, i, "dlna")
			a.finds(time.Second, finding{"PLAYING", 70, false})
			a.finds(time.Second, finding{"PLAYING", 71, false})
			a.is("too far back", 102, 100)

			a = seekTo100(t, i, "dlna")
			a.finds(time.Second, finding{"PLAYING", 90, false})
			a.finds(time.Second, finding{"PLAYING", 95, false})
			a.is("further on than it can have played", 102, 100)
		})
		t.Run(f.name+", the old place", func(t *testing.T) {
			says := finding{"PLAYING", 0, false}
			a := &afterSeek{t: t, follower: f.at(t, "dlna", 95, 100, func(float64) (string, float64) { return says.state, says.at })}
			for s := range 3 {
				says.at = 96 + float64(s)
				a.pass(time.Second)
				a.look()
			}
			a.is("it plays on there", 103, 100)
		})
	}
}

// onKeyframes is a TV at 33 of a video with a keyframe every so often, told to go somewhere: it says
// that, then the keyframe before, and goes on from there. It's as each look finds it, a second apart.
type onKeyframes struct {
	*afterSeek
	every float64
}

func newOnKeyframes(t *testing.T, i int, every float64) *onKeyframes {
	k := &onKeyframes{afterSeek: seekTo100(t, i, "dlna"), every: every}
	k.do("seek 32")
	k.finds(time.Second, finding{"PLAYING", 33, false})
	k.is("to begin with", 33, 33)
	return k
}

// lands has it go where it was told to last, and says where it was told to go then.
func (k *onKeyframes) lands() (told float64) {
	asked := k.told()
	at := math.Floor(asked/k.every) * k.every
	k.finds(500*time.Millisecond, finding{"PLAYING", asked, false})
	k.finds(time.Second, finding{"PLAYING", at, false})
	k.finds(time.Second, finding{"PLAYING", at + 1, false})
	return k.told()
}

// +5 that lands before where it was is taken on, past the next keyframe (#781).
func TestAJumpOnThatLandsBeforeGoesOn(t *testing.T) {
	for i, f := range followers[:1] { // (a broadcast's TVs stay together)
		t.Run(f.name, func(t *testing.T) {
			k := newOnKeyframes(t, i, 10)
			k.do("seek +5")
			if told := k.lands(); told != 46 {
				t.Fatalf("38 landed on 30, and it was taken to %g then", told)
			}
			if told := k.lands(); told != 46 {
				t.Errorf("46 landed on 40, and it was taken to %g then", told)
			}
			k.is("on the next keyframe", 41, 41)

			k.do("seek +5") // the next press has its own
			if told := k.lands(); told != 52 {
				t.Errorf("46 landed on 40 again, and it was taken to %g then", told)
			}
		})
	}
}

// Only once: when that lands before where it was too, the TV stays there, and status says so.
func TestAJumpOnGoesOnOnce(t *testing.T) {
	for i, f := range followers[:1] { // (a broadcast's TVs stay together)
		t.Run(f.name, func(t *testing.T) {
			k := newOnKeyframes(t, i, 10)
			k.do("seek +1")
			if told := k.lands(); told != 38 {
				t.Fatalf("34 landed on 30, and it was taken to %g then", told)
			}
			if told := k.lands(); told != 38 {
				t.Errorf("38 landed on 30 too, and it was taken to %g then", told)
			}
			k.is("where the TV stays", 31, 31)
			k.finds(time.Second, finding{"PLAYING", 32, false})
			k.is("and goes on", 32, 32)
		})
	}
}

// A jump to a time stays where it lands, though that's before where it was; so does a jump back, and one on
// that lands no further back than it was.
func TestAnyOtherJumpStaysWhereItLands(t *testing.T) {
	for i, f := range followers {
		for _, c := range []struct {
			cmd        string
			told, land float64
		}{{"seek 35", 35, 30}, {"seek 28", 28, 20}, {"seek +12", 45, 40}} {
			t.Run(f.name+", "+c.cmd, func(t *testing.T) {
				k := newOnKeyframes(t, i, 10)
				k.do(c.cmd)
				if told := k.lands(); told != c.told {
					t.Errorf("then it was taken to %g", told)
				}
				k.is("where it landed", c.land+1, c.land+1)
			})
		}
	}
}

// A jump on that lands on its target, or past it, is over: the TV is told nothing more.
func TestAJumpOnThatLandsRightIsOver(t *testing.T) {
	for i, f := range followers {
		for _, says := range [][]float64{{38, 39, 40, 41, 42}, {39, 40, 41, 42}, {30, 38, 39, 40, 41, 42}} { // a look may miss the target; or one earlier second, then there
			t.Run(fmt.Sprintf("%s, %g first", f.name, says[0]), func(t *testing.T) {
				k := newOnKeyframes(t, i, 10)
				k.do("seek +5")
				for _, at := range says {
					k.finds(time.Second, finding{"PLAYING", at, false})
					if told := k.told(); told != 38 {
						t.Fatalf("at %g it was taken to %g", at, told)
					}
				}
				k.is("it plays on", 42, 42)
			})
		}
	}
}

// A broadcast's TVs stay where +5 lands them: each went by its own place, and one could go on without
// the others.
func TestABroadcastsJumpOnKeepsItsTVsTogether(t *testing.T) {
	w, to := newWall(t, "a sony", "b sony")
	w.plays(to, w.film("a.mp4"))
	w.states("a playing", "b playing")
	w.pass(graceLoad + time.Second)
	w.put(func() { w.tvs["a"].at, w.tvs["b"].at = 31, 30 })
	w.lookedAt("a", "b")
	w.put(func() { w.tvs["a"].told, w.tvs["b"].told = nil, nil })
	w.do("seek", nil, "+5")
	for _, at := range []float64{36, 30, 31, 32, 33} {
		w.goesTo(at, "a", "b")
		w.lookedAt("a", "b")
	}
	if a, b := w.place("a"), w.place("b"); a != 33 || b != 33 {
		t.Errorf("at %d and %d, both TVs at 33", a, b)
	}
	w.told("a", "seek 36")
	w.told("b", "seek 36")
}

// What a TV says in turn, a second apart, tells that it runs from the keyframe before, or not.
func TestWhatATVSaysTellsWhereItLanded(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		name string
		seek taken
		says []float64
		runs bool
	}{
		{"on the keyframe", taken{}.takes(35, 136, 137, now), []float64{35, 30, 31}, true},
		{"it never said the target", taken{}.takes(35, 136, 137, now), []float64{30, 31}, true},
		{"a resume", resumedAt(35, now), []float64{30, 31, 32}, false},
		{"on from where the seek before landed, perhaps", taken{}.takes(35, 136, 137, now.Add(-time.Second)).takes(40, 35, 36, now), []float64{31, 32, 33}, false},
		{"the keyframe just before its old place, the target missed", taken{}.takes(47, 42, 42, now), []float64{40, 41}, true},
		{"and that a second before what the TV said last", taken{}.takes(46, 41, 42, now), []float64{40, 41}, true},
		{"one second before that, then its old place", taken{}.takes(47, 42, 42, now), []float64{40, 44, 45}, false},
		{"there, then on the keyframe", taken{}.takes(35, 20, 21, now.Add(-time.Second)).takes(40, 35, 36, now), []float64{40, 30, 31}, true},
	} {
		runs := false
		for i, tv := range c.says {
			if runs, _ = c.seek.says(tv, now.Add(time.Duration(i+1)*time.Second)); runs && i < len(c.says)-1 {
				t.Errorf("%s: at %g it runs already", c.name, tv)
			}
		}
		if runs != c.runs {
			t.Errorf("%s: %t", c.name, runs)
		}
	}
	seek := taken{}.takes(38, 33, 33, now)
	seek.onward = true
	seek.says(38, now.Add(time.Second))
	seek.says(30, now.Add(2*time.Second))
	for length, want := range map[float64]bool{0: true, 49: true, 48: false} {
		if to, ok := seek.further(length); to != 46 || ok != want {
			t.Errorf("%g s long: on to %g: %t", length, to, ok)
		}
	}
}

// A Cast device says where it landed to the millisecond.
func TestACastDevicesSeekToAKeyframe(t *testing.T) {
	k := newTable(t)
	k.do("play", cast(on("192.0.2.1")), k.film("a.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.say, tv.length = looked{state: "PLAYING"}, 600
	k.begins(tv)
	k.after(graceLoad + time.Second)
	tv.at = 136.4
	k.after(time.Second)
	k.do("seek", nil, "35")
	for _, at := range []float64{30.7, 31.7, 32.7} {
		tv.at = at
		k.after(time.Second)
	}
	if k.shows() != 32 || k.sure() != 32.7 {
		t.Errorf("it's at %d, what's kept %g", k.shows(), k.sure())
	}
}
