package caster

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// A DLNA TV says where it is in whole seconds, so status can only know it to a second (#666).
// These are of a TV whose own clock runs on in fractions, looked at some way into its second.

// shows is where the queue's status says it is now.
func (k *table) shows() int {
	st := k.Status()
	return int(number(st.as(k.clock).Get("position")))
}

// into plays a video on a TV that's so far into its second as a look comes, looks this far apart,
// and says where status was each quarter of a second. to moves the clocks on.
func into(t *testing.T, kind string, fraction float64, apart time.Duration) (k *table, tv *stage, at *float64, to func(d time.Duration, runs bool)) {
	t.Helper()
	k = newTable(t)
	tv = playingTo12(t, k, kind)
	k.after(graceLoad)
	at = new(float64)
	*at = 100 + fraction
	tv.at, tv.length = 100, 7200
	k.after(0)
	next := k.clock.Add(apart)
	to = func(d time.Duration, runs bool) {
		for end := k.clock.Add(d); k.clock.Before(end); {
			step := min(50*time.Millisecond, end.Sub(k.clock))
			k.clock = k.clock.Add(step)
			if runs {
				*at += step.Seconds()
			}
			tv.at = math.Floor(*at + 1e-9)
			if !k.clock.Before(next) {
				k.after(0)
				next = k.clock.Add(apart)
			}
		}
	}
	return k, tv, at, to
}

// Paused, by beam or on the TV's own remote, status doesn't go back from where it was. Once the
// TV itself says it's paused, a look later, its second is final: status goes to it if that's one
// ahead, and then stands, not moving as the grace ends. What's kept to resume from is the TV's own.
func TestAPausedStatusStands(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		for _, remote := range []bool{false, true} {
			for tenth := range 10 {
				for _, played := range []time.Duration{3 * time.Second, 5300 * time.Millisecond, 7550 * time.Millisecond, 9900 * time.Millisecond} {
					t.Run(fmt.Sprintf("%s, remote %t, %d tenths into its second, after %s", kind, remote, tenth, played), func(t *testing.T) {
						k, tv, _, to := into(t, kind, float64(tenth)/10, 1050*time.Millisecond)
						to(played, true)
						was := k.shows()
						if remote {
							tv.say.state = "PAUSED_PLAYBACK"
							for k.state == "playing" { // until a look sees it
								to(50*time.Millisecond, false)
								if got := k.shows(); got < was {
									t.Fatalf("paused on the TV: back from %d to %d", was, got)
								} else if k.state == "playing" {
									was = got
								}
							}
						} else {
							k.do("pause", nil)
							tv.say.state = "PAUSED_PLAYBACK"
						}
						paused := k.shows()
						if k.state != "paused" || paused < was || paused > was+1 {
							t.Fatalf("%s at %d, from %d", k.state, paused, was)
						}
						if !remote {
							to(1100*time.Millisecond, false) // the first look that finds it paused
							if got := k.shows(); got != max(paused, int(tv.at)) {
								t.Fatalf("paused at %d, and the TV says at %g: at %d", paused, tv.at, got)
							} else {
								paused = got
							}
						}
						for range 40 {
							to(250*time.Millisecond, false)
							if got := k.shows(); got != paused {
								t.Fatalf("paused at %d, then at %d; the TV at %g", paused, got, tv.at)
							}
						}
						if off := float64(paused) - tv.at; off < 0 || off > 1 {
							t.Errorf("paused at %d, the TV at %g", paused, tv.at)
						}
						if k.sure() != tv.at {
							t.Errorf("what's kept goes by %g, the TV at %g", k.sure(), tv.at)
						}
					})
				}
			}
		}
	}
}

// A TV taken elsewhere while paused, by more than the second status can't tell, is followed.
func TestAPausedStatusFollowsTheTVElsewhere(t *testing.T) {
	for _, moved := range []float64{-30, -2, 2, 30} {
		k, tv, at, to := into(t, "dlna", 0, time.Second)
		to(5*time.Second, true)
		k.do("pause", nil)
		tv.say.state = "PAUSED_PLAYBACK"
		to(6*time.Second, false)
		*at = float64(k.shows()) + moved
		to(2*time.Second, false)
		if got := k.shows(); float64(got) != tv.at || k.sure() != tv.at {
			t.Errorf("taken %g s away to %g, paused: at %d, and what's kept goes by %g", moved, tv.at, got, k.sure())
		}
	}
}

// As it plays, status never goes back, and is never more than a second from the TV's whole second,
// however its looks fall in it: nor as the TV's clock stands for a while, or lags a little. (Looks
// well over a second apart find a clock that stands too late for that, so they're left out there.)
func TestStatusNeverGoesBackAsATVPlays(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		for tenth := range 10 {
			for _, apart := range []time.Duration{700 * time.Millisecond, time.Second, 1050 * time.Millisecond, 1300 * time.Millisecond} {
				for _, stands := range []time.Duration{0, 400 * time.Millisecond, 4 * time.Second} {
					if stands > time.Second && apart > 1100*time.Millisecond {
						continue
					}
					t.Run(fmt.Sprintf("%s, %d tenths, looks %s apart, stands %s", kind, tenth, apart, stands), func(t *testing.T) {
						k, tv, _, to := into(t, kind, float64(tenth)/10, apart)
						last := k.shows()
						follow := func(d time.Duration, runs bool) {
							t.Helper()
							for range d / (50 * time.Millisecond) {
								to(50*time.Millisecond, runs)
								got := k.shows()
								if got < last {
									t.Fatalf("back from %d to %d, the TV at %g", last, got, tv.at)
								}
								if off := float64(got) - tv.at; off > 1 || off < -2 || off < -1 && apart <= time.Second {
									t.Fatalf("at %d, the TV at %g", got, tv.at)
								}
								if k.sure() > tv.at {
									t.Fatalf("what's kept goes by %g, the TV at %g", k.sure(), tv.at)
								}
								last = got
							}
						}
						follow(6*time.Second, true)
						follow(stands, false)
						follow(12*time.Second, true)
					})
				}
			}
		}
	}
}

// A look with no answer, or that doesn't say where it is, stops the count but doesn't take status
// back to the second the TV last said; nor does a pause seen before a load's grace is over.
func TestAnUnansweredLookDoesntTakeStatusBack(t *testing.T) {
	for _, tc := range []string{"no answer", "no position"} {
		t.Run(tc, func(t *testing.T) {
			k, tv, at, to := into(t, "dlna", 0.1, 1300*time.Millisecond)
			to(6450*time.Millisecond, true) // just before a look
			last, kept := k.shows(), k.sure()
			tv.unknown = tc == "no position"
			if tc == "no answer" {
				tv.say.state = "?"
			}
			for range 60 {
				to(50*time.Millisecond, true)
				if got := k.shows(); got < last || float64(got) > *at || k.sure() != kept {
					t.Fatalf("from %d to %d, the TV at %g; what's kept goes by %g, last said %g", last, got, *at, k.sure(), kept)
				} else {
					last = got
				}
			}
			tv.unknown, tv.say.state = false, "PLAYING"
			to(2*time.Second, true)
			if got := k.shows(); math.Abs(float64(got)-tv.at) > 1 {
				t.Errorf("it answers again: at %d, the TV at %g", got, tv.at)
			}
		})
	}
}

// The longer it's watched, the closer status knows where in its second the TV is: each look says
// it's no earlier than that second's start, and the looks fall all over it.
func TestStatusComesCloserToTheTVAsItPlays(t *testing.T) {
	k, _, at, to := into(t, "dlna", 0.9, 1050*time.Millisecond)
	to(25*time.Second, true)
	for range 200 {
		to(50*time.Millisecond, true)
		if behind := *at - k.where(); behind < -0.06 || behind > 0.11 {
			t.Fatalf("after 25 s and more: %g behind the TV", behind)
		}
	}
}

// asOne is one TV in the queue or in a broadcast, paused as status has it at 105, just looked at.
var asOne = []struct {
	name string
	at   func(*testing.T, bool) followed
}{{"queue", playerAt}, {"broadcast", memberAt}}

// The TV's word after a pause, look by look within the grace and then after it, and where status
// goes by it. It moves once at most, to a second ahead; never back; and to anywhere further off
// only once the grace is over (#666).
func TestAPauseSettlesOnTheTVsWord(t *testing.T) {
	type said struct {
		state string
		at    float64 // from where status is as it's paused
		want  float64 // and where status is then
	}
	const paused, playing = "PAUSED_PLAYBACK", "PLAYING"
	for _, tc := range []struct {
		name string
		in   []said // a look each, a second apart; the 4th is the last in the grace
		kept float64
	}{
		{"the same second", []said{{paused, 0, 0}, {paused, 0, 0}, {paused, 0, 0}, {paused, 0, 0}, {paused, 0, 0}}, 0},
		{"one ahead", []said{{paused, 1, 1}, {paused, 1, 1}, {paused, 1, 1}, {paused, 1, 1}, {paused, 1, 1}}, 1},
		{"one ahead, a look late", []said{{playing, 1, 0}, {paused, 1, 1}, {paused, 1, 1}, {paused, 1, 1}, {paused, 1, 1}}, 1},
		{"one ahead, an old position first", []said{{paused, 0, 0}, {paused, 1, 1}, {paused, 1, 1}, {paused, 1, 1}, {paused, 1, 1}}, 1},
		{"one ahead, a position behind first", []said{{paused, -1, 0}, {paused, 1, 1}, {paused, 1, 1}, {paused, 1, 1}, {paused, 1, 1}}, 1},
		{"one ahead, known after the grace", []said{{paused, 0, 0}, {paused, 0, 0}, {paused, 0, 0}, {paused, 0, 0}, {paused, 1, 1}, {paused, 1, 1}}, 1},
		{"one ahead, long after", []said{{paused, 0, 0}, {paused, 0, 0}, {paused, 0, 0}, {paused, 0, 0}, {paused, 0, 0}, {paused, 1, 0}}, 1},
		{"one ahead, then another", []said{{paused, 1, 1}, {paused, 2, 1}, {paused, 2, 1}, {paused, 2, 1}, {paused, 2, 1}}, 2},
		{"one behind", []said{{paused, -1, 0}, {paused, -1, 0}, {paused, -1, 0}, {paused, -1, 0}, {paused, -1, 0}}, -1},
		{"far ahead", []said{{paused, 9, 0}, {paused, 9, 0}, {paused, 9, 0}, {paused, 9, 0}, {paused, 9, 9}}, 9},
		{"far behind", []said{{paused, -9, 0}, {paused, -9, 0}, {paused, -9, 0}, {paused, -9, 0}, {paused, -9, -9}}, -9},
	} {
		for _, kind := range asOne {
			t.Run(kind.name+", "+tc.name, func(t *testing.T) {
				f := kind.at(t, false)
				for range 9 {
					f.act("plays")
				}
				from := f.tv.at
				f.do("pause", 0)
				for i, l := range tc.in {
					f.tv.say.state, f.tv.at = l.state, from+l.at
					f.look()
					if got, _ := f.at(); f.doing() != "paused" || math.Floor(got) != from+l.want {
						t.Fatalf("look %d, the TV %s at %+g: %s at %+g, want %+g", i+1, l.state, l.at, f.doing(), got-from, l.want)
					}
				}
				if got := f.sure(); got != from+tc.kept {
					t.Errorf("what's kept goes by %+g, want %+g", got-from, tc.kept)
				}
			})
		}
	}
}

// Whatever a paused TV says and when, its second coming on by up to two or a look missing it, status
// moves at most once in a pause, and never back.
func TestAPausedStatusMovesOnceAtMost(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			moved := 0
			for seed := range int64(300) {
				r := rand.New(rand.NewSource(seed))
				f := kind.at(t, false)
				for range 9 {
					f.act("plays")
				}
				from := f.tv.at
				f.do("pause", 0)
				last, moves, off := from, 0, float64(r.Intn(3)-1)
				var said []string
				for look := range 12 {
					if off < 2 && r.Intn(4) == 0 {
						off++
					}
					f.tv.at, f.tv.unknown = from+off, r.Intn(5) == 0
					f.tv.say.state = "PAUSED_PLAYBACK"
					if look < 4 {
						f.tv.say.state = []string{"PAUSED_PLAYBACK", "PAUSED_PLAYBACK", "PLAYING", "?"}[r.Intn(4)]
					}
					f.look()
					said = append(said, fmt.Sprintf("%s %+g (known %t)", f.tv.say.state, off, !f.tv.unknown))
					got, _ := f.at()
					if got != last {
						moves++
					}
					if f.doing() != "paused" || got < last || moves > 1 {
						t.Fatalf("seed %d: %s at %+g, from %+g, moved %d times: %s", seed, f.doing(), got-from, last-from, moves, strings.Join(said, ", "))
					}
					last = got
				}
				moved += moves
			}
			if moved == 0 {
				t.Error("it never moved: nothing was tested")
			}
		})
	}
}

// A position behind the one the TV had said may be from before, so in the grace it isn't kept to
// resume from; it is once the grace is over.
func TestAPlaceBehindIsKeptOnlyAfterTheGrace(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			for range 9 {
				f.act("plays")
			}
			from := f.tv.at
			f.do("pause", 0)
			f.tv.say.state, f.tv.at = "PAUSED_PLAYBACK", from-1
			for look := 1; look <= 5; look++ {
				f.look()
				want := from
				if look == 5 {
					want--
				}
				if got := f.sure(); got != want {
					t.Errorf("look %d: what's kept goes by %+g, want %+g", look, got-from, want-from)
				}
			}
		})
	}
}

// Taken elsewhere from beam while paused, a TV may still say its old place for a while: what it
// says a second ahead goes only once the grace is over, and then it does.
func TestASeekWhilePausedIsSettledAfterTheGrace(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			for range 9 {
				f.act("plays")
			}
			f.do("pause", 0)
			f.tv.say.state = "PAUSED_PLAYBACK"
			for range 6 {
				f.look()
			}
			to := f.tv.at - 1
			f.do("seek", to)
			f.tv.say.state, f.tv.at = "PAUSED_PLAYBACK", to+1
			for look := 1; look <= 5; look++ {
				f.look()
				want := to
				if look == 5 {
					want++
				}
				if got, _ := f.at(); f.doing() != "paused" || got != want {
					t.Errorf("look %d: %s at %+g, want %+g", look, f.doing(), got-to, want-to)
				}
			}
		})
	}
}

// A pause soon after a seek isn't settled by what the TV says in its grace: that may be from before.
// It's settled once the grace is over. So is one after that, resumed and paused again.
func TestAPauseInASeeksGraceIsSettledAfterIt(t *testing.T) {
	for _, kind := range asOne {
		for _, again := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, resumed and paused again: %t", kind.name, again), func(t *testing.T) {
				f := kind.at(t, false)
				for range 9 {
					f.act("plays")
				}
				f.do("pause", 0)
				f.do("resume", 0)
				f.do("seek", f.tv.at-1) // the TV still says where it was, a second or two ahead
				f.tv.say.state = "PLAYING"
				f.look()
				f.do("pause", 0)
				if again {
					f.do("resume", 0)
					f.do("pause", 0)
				}
				was, _ := f.at()
				f.tv.say.state, f.tv.at = "PAUSED_PLAYBACK", math.Floor(was)+1 // from before, or not: it can't be told
				for range 3 {
					f.look()
					if got, _ := f.at(); got != was {
						t.Fatalf("in the grace: from %g to %g, the TV at %g", was, got, f.tv.at)
					}
				}
				f.look()
				f.look()
				if got, _ := f.at(); got != f.tv.at || f.sure() != f.tv.at {
					t.Errorf("after it: at %g, what's kept at %g, the TV at %g", got, f.sure(), f.tv.at)
				}
			})
		}
	}
}

// A pause soon after a resume is settled at the TV's word. Where it was paused before, it has been:
// that doesn't take status back, nor keep it from the TV's second once it says it.
func TestAPauseSoonAfterAResumeIsSettledAtOnce(t *testing.T) {
	for _, kind := range asOne {
		for _, looked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, a look in the pause before: %t", kind.name, looked), func(t *testing.T) {
				f := kind.at(t, false)
				for range 9 {
					f.act("plays")
				}
				f.do("pause", 0)
				if looked {
					f.tv.say.state = "PAUSED_PLAYBACK"
					f.look()
				}
				f.do("resume", 0)
				f.tv.say.state = "TRANSITIONING"
				f.look()
				f.do("pause", 0)
				f.tv.say.state = "PAUSED_PLAYBACK" // still, where it was
				was, _ := f.at()
				f.look()
				if got, _ := f.at(); got != was {
					t.Errorf("as the TV says where it was, %g: from %g to %g", f.tv.at, was, got)
				}
				f.tv.at = math.Floor(was) + 1
				f.look()
				if got, _ := f.at(); got != f.tv.at || f.sure() != f.tv.at {
					t.Errorf("at %g, what's kept at %g, the TV at %g", got, f.sure(), f.tv.at)
				}
			})
		}
	}
}

// The same for a broadcast's TV in a load's grace, and past a resume's grace with no look since.
func TestABroadcastPausedBeforeTheTVIsFollowedWaits(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for name, set := range map[string]func(m *member){
		"a load's grace":     func(m *member) { m.heard.graceEnd = now.Add(time.Second) },
		"no look since then": func(m *member) { m.pos.goesOn = now.Add(-graceSeek - time.Millisecond) },
	} {
		clock := now
		g := &broadcast{now: func() time.Time { return clock }, ctx: context.Background(), changed: func() {}, formats: map[bool]*format{false: {}}, paused: true, pauses: 1}
		screen := &stage{say: looked{state: "PLAYING"}, at: 100}
		m := &member{g: g, tv: tv{screen: screen}, kind: "lg", via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 7200}, pos: memberPosition{at: 100, seen: now}}
		set(m)
		if err := m.catchUp(); err != nil {
			t.Fatal(err)
		}
		was := m.shown()
		clock, screen.at, screen.say.state = clock.Add(time.Second), math.Floor(was)+1, "PAUSED_PLAYBACK"
		m.look()
		if got := m.shown(); m.state != "paused" || got != was {
			t.Errorf("%s: %s from %g to %g, the TV at %g", name, m.state, was, got, screen.at)
		}
	}
}

// Paused on its own remote, the TV has said its second in the look that found it so.
func TestAPauseOnTheTVIsSettledAtOnce(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			f.do("seek", 600)
			for _, f.tv.at = range []float64{601, 602, 603, 604, 605} {
				f.look()
			}
			f.tv.at, f.tv.say.state = 606, "PAUSED_PLAYBACK"
			f.look()
			f.tv.at = 607
			f.look()
			if got, _ := f.at(); f.doing() != "paused" || math.Floor(got) != 606 {
				t.Errorf("%s at %g, want 606", f.doing(), got)
			}
		})
	}
}

// Paused as an LG's count goes on from a loading mid-play (#664), status holds there: the TV's
// second, one ahead of the hold too, is only believed once the grace is over.
func TestAPausedHoldIsntSettledInTheGrace(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			for range 9 {
				f.act("plays")
			}
			for range 3 {
				f.act("loads")
			}
			f.do("pause", 0)
			was, _ := f.at()
			f.tv.say.state, f.tv.at = "PAUSED_PLAYBACK", math.Floor(was)+1
			for range 3 {
				f.look()
				if got, _ := f.at(); got != was {
					t.Fatalf("from %g to %g, the TV at %g", was, got, f.tv.at)
				}
			}
		})
	}
}

// Paused as an LG's clock stands at 0:00 after a load, past the load's grace (#636): the same.
func TestAPausedStandIsntSettledInTheGrace(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			f.stand()
			f.do("pause", 0)
			was, _ := f.at()
			f.tv.say.state, f.tv.at = "PAUSED_PLAYBACK", math.Floor(was)+1
			for range 3 {
				f.look()
				if got, _ := f.at(); f.doing() != "paused" || got != was || was < 7 {
					t.Fatalf("%s: from %g to %g, the TV at %g", f.doing(), was, got, f.tv.at)
				}
			}
		})
	}
}

// A status that's a second behind a paused TV, as it was known too late to move for, goes on from
// where the TV said as it's resumed.
func TestAResumeGoesOnFromTheTVsSecond(t *testing.T) {
	for _, kind := range asOne {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			for range 9 {
				f.act("plays")
			}
			f.do("pause", 0)
			f.tv.say.state = "PAUSED_PLAYBACK"
			for range 6 {
				f.look()
			}
			f.tv.at++ // known too late to move for
			f.look()
			paused, _ := f.at()
			if math.Floor(paused) != f.tv.at-1 || f.sure() != f.tv.at {
				t.Fatalf("paused at %g, what's kept at %g, the TV at %g", paused, f.sure(), f.tv.at)
			}
			f.do("resume", 0)
			if got, _ := f.at(); got != f.tv.at {
				t.Errorf("resumed at %g, the TV at %g", got, f.tv.at)
			}
		})
	}
}

// The same in a broadcast.
func TestABroadcastsPausedStatusStands(t *testing.T) {
	for _, kind := range []string{"lg", "samsung"} {
		for _, remote := range []bool{false, true} {
			for tenth := range 10 {
				t.Run(fmt.Sprintf("%s, remote %t, %d tenths into its second", kind, remote, tenth), func(t *testing.T) {
					now := time.Unix(1_800_000_000, 0)
					g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {}, formats: map[bool]*format{false: {}}}
					tv0 := &stage{say: looked{state: "PLAYING"}, at: 100}
					m := &member{g: g, tv: tv{screen: tv0}, kind: kind, via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 7200}, pos: memberPosition{at: 100, seen: now}}
					m.heard.clock.observe(99, now)
					at := 100 + float64(tenth)/10
					goes := func(d time.Duration, runs bool) {
						now = now.Add(d)
						if runs {
							at += d.Seconds()
						}
						tv0.at = math.Floor(at + 1e-9)
					}
					for range 5 {
						goes(time.Second, true)
						m.look()
					}
					goes(500*time.Millisecond, true)
					was := int(m.shown())
					if remote {
						tv0.say.state = "PAUSED_PLAYBACK"
						m.look()
					} else {
						g.paused, g.pauses = true, 1
						if err := m.catchUp(); err != nil {
							t.Fatal(err)
						}
						tv0.say.state = "PAUSED_PLAYBACK"
					}
					paused := int(m.shown())
					if remote && paused != int(tv0.at) || !remote && m.sure() != 105 {
						t.Errorf("paused at %d, what's kept at %g; the TV at %g, and at 105 as last looked at", paused, m.sure(), tv0.at)
					}
					if m.state != "paused" || paused < was || paused > was+1 {
						t.Fatalf("%s at %d, from %d", m.state, paused, was)
					}
					for i := range 10 {
						goes(time.Second, false)
						m.look()
						if i == 0 && !remote { // the TV's second is final
							paused = max(paused, int(tv0.at))
						}
						if got := int(m.shown()); got != paused {
							t.Fatalf("paused at %d, then at %d; the TV at %g", paused, got, tv0.at)
						}
					}
					if off := float64(paused) - tv0.at; off < 0 || off > 1 || m.sure() != tv0.at {
						t.Errorf("paused at %d, what's kept at %g, the TV at %g", paused, m.sure(), tv0.at)
					}
					before := m.pos.at - m.pos.ahead
					g.paused, g.pauses = false, g.pauses+1
					m.asked.owes = m.asked.owes || remote // (as catchUp has it, once beam has paused it too)
					if err := m.catchUp(); err != nil {
						t.Fatal(err)
					}
					if got := m.shown(); m.state != "playing" || got < before || got < float64(paused) {
						t.Errorf("resumed at %g: %s, from %d, the TV at %g", got, m.state, paused, before)
					}
					g.paused, g.pauses = true, g.pauses+1
					if err := m.catchUp(); err != nil {
						t.Fatal(err)
					}
					now = now.Add(graceSeek)
					at += 30
					goes(time.Second, false)
					m.look()
					if got := m.shown(); got != tv0.at || m.sure() != tv0.at {
						t.Errorf("taken 30 s on to %g, paused: at %g", tv0.at, got)
					}
				})
			}
		}
	}
}

// In the grace of a load, once the TV's clock was seen to run, status goes by it: not back at a
// look that finds the same second, nor at a pause from the TV's own remote.
func TestStatusNeverGoesBackInALoadsGrace(t *testing.T) {
	for _, state := range []string{"PLAYING", "PAUSED_PLAYBACK"} {
		t.Run(state, func(t *testing.T) {
			k := newTable(t)
			tv := midPlay(t, k) // its clock has just come to 3
			k.clock = k.clock.Add(1050 * time.Millisecond)
			before := k.shows()
			tv.say.state = state
			k.after(0)
			if !k.clock.Before(k.heard.graceEnd) {
				t.Fatal("the load's grace is over")
			}
			if got := k.shows(); before != 4 || got != before || k.sure() != 3 {
				t.Errorf("from %d to %d, the TV still at 3; what's kept goes by %g", before, got, k.sure())
			}
		})
	}
}

// Paused on its own remote without saying where it is, a TV doesn't take status back to the second
// it last said.
func TestARemotePauseThatDoesntSayWhereDoesntTakeStatusBack(t *testing.T) {
	k, tv, _, to := into(t, "dlna", 0.1, 1300*time.Millisecond)
	to(6450*time.Millisecond, true) // just before a look
	last, kept := k.shows(), k.sure()
	tv.say.state, tv.unknown = "PAUSED_PLAYBACK", true
	to(200*time.Millisecond, false)
	if got := k.shows(); k.state != "paused" || got != last || float64(last) != kept+1 || k.sure() != kept {
		t.Errorf("%s at %d, from %d; what's kept goes by %g, not %g", k.state, got, last, k.sure(), kept)
	}
}

// A second ahead of the TV, status counts on slowly, though the next look is slow to come: up to
// just short of three seconds on from where the TV said it was.
func TestStatusEasesIntoStepWithTheTV(t *testing.T) {
	k, tv, _, to := into(t, "dlna", 0, time.Second)
	to(5*time.Second, true)
	tv.at = 105
	k.clock = k.clock.Add(time.Second)
	k.pos.goesTo(106)
	k.pos.runsFrom = time.Time{}
	k.clock = k.clock.Add(time.Second)
	k.queuePlayer.heard.clock.from = 104
	k.after(0)
	for _, c := range []struct {
		later time.Duration
		want  int
	}{{0, 106}, {1400 * time.Millisecond, 106}, {1600 * time.Millisecond, 107}, {2900 * time.Millisecond, 107}, {5 * time.Second, 107}} {
		st := k.Status()
		if got := int(number(st.as(k.clock.Add(c.later)).Get("position"))); got != c.want {
			t.Errorf("%s after the TV said 105, status at 106: at %d, want %d", c.later, got, c.want)
		}
	}
}

// A Cast device says where it is to the millisecond: status goes by that, not by its own count.
func TestACastDevicesPlaceIsExact(t *testing.T) {
	k, tv, _, _ := into(t, "dlna", 0, time.Second)
	k.tv.via = "chromecast"
	for _, at := range []float64{100.9, 101.2, 102.1} {
		tv.at = at
		k.after(time.Second)
		if got := k.where(); math.Abs(got-at) > 1e-6 {
			t.Errorf("the device at %g: at %g", at, got)
		}
	}
}

// A conversion whose clock stands as it plays goes by the stream's reads from where the TV said it
// was: the second status came to as it waited isn't counted twice.
func TestAStalledClocksEstimateStartsAtTheTVsSecond(t *testing.T) {
	f := playerAt(t, true)
	for range 9 {
		f.act("plays")
	}
	from := f.tv.at
	for stood := 1; stood <= 12; stood++ {
		f.act("stands")
		if _, _, stuck := f.counts(); stuck {
			if status, _ := f.at(); status > from+float64(stood) || status < from+float64(stood)-1 {
				t.Errorf("%d s after its clock stood at %g: at %g", stood, from, status)
			}
			return
		}
	}
	t.Fatal("it doesn't go by the stream")
}

// A broadcast's LG that's paused on its own remote as status is a second ahead of its clock, after
// a seek: status stays there.
func TestABroadcastPausedAheadOfTheTVStays(t *testing.T) {
	f := memberAt(t, false)
	for range 9 {
		f.act("plays")
	}
	f.do("seek", 600)
	f.tv.say.state = "PLAYING"
	for _, f.tv.at = range []float64{600, 600, 601, 601} {
		f.look()
	}
	was, _ := f.at()
	f.tv.at, f.tv.say.state = 601, "PAUSED_PLAYBACK"
	f.look()
	if got, _ := f.at(); f.doing() != "paused" || math.Floor(got) != 602 || got < was || f.sure() != 601 {
		t.Errorf("%s at %g, from %g; what's kept goes by %g, the TV at 601", f.doing(), got, was, f.sure())
	}
}

// Paused from beam, a broadcast's other TVs are taken to where its leader had played on to, however
// long ago it last said where it is, until it says again: what's kept is by its word all along.
func TestABroadcastPausedGoesOnFromWhereItPlayedTo(t *testing.T) {
	for _, tc := range []struct {
		name   string
		played float64 // since the leader last said where it is
	}{{"half a second", 0.5}, {"20 s, not saying where", 20}} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1_800_000_000, 0)
			g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {}, formats: map[bool]*format{false: {}}}
			screen := &stage{say: looked{state: "PLAYING"}, unknown: true}
			m := &member{g: g, tv: tv{screen: screen}, kind: "lg", via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 7200}, pos: memberPosition{at: 500, seen: now}}
			g.members = []*member{m}
			is := func(when string, where, sure float64) {
				t.Helper()
				if got, kept := g.where(m), m.sure(); got != where || kept != sure {
					t.Errorf("%s: others taken to %g, want %g; what's kept goes by %g, want %g", when, got, where, kept, sure)
				}
			}
			do := func(paused bool) {
				g.paused, g.pauses = paused, g.pauses+1
				if err := m.catchUp(); err != nil {
					t.Fatal(err)
				}
			}
			for left := tc.played; left > 0; left-- {
				now = now.Add(time.Duration(min(left, 1) * float64(time.Second)))
				m.look()
			}
			to := 500 + tc.played
			is("playing", to, 500)
			do(true)
			is("paused", to, 500)
			now = now.Add(graceSeek + time.Second)
			m.look()
			is("paused, still not saying where", to, 500)
			do(false)
			now = now.Add(2 * time.Second)
			is("resumed, 2 s on", to+2, 500)
			do(true)
			is("paused again", to+2, 500)
			screen.unknown, screen.at, screen.say.state = false, 530, "PAUSED_PLAYBACK"
			now = now.Add(graceSeek + time.Second)
			m.look()
			is("it says where", 530, 530)
			do(false)
			now = now.Add(graceSeek + time.Second)
			screen.at, screen.say.state = 535, "PLAYING"
			m.look()
			now = now.Add(500 * time.Millisecond)
			do(true)
			is("paused as it's followed", 535.5, 535)
			now = now.Add(time.Second) // in the grace
			screen.at, screen.say.state = 536, "PAUSED_PLAYBACK"
			m.look()
			is("it says where, in the grace", 536, 536)
			do(false)
			now = now.Add(3 * time.Second)
			do(true)
			g.from, m.order.jump = 100, true // a seek
			if err := m.catchUp(); err != nil {
				t.Fatal(err)
			}
			is("taken elsewhere", 100, 100)
		})
	}
}
