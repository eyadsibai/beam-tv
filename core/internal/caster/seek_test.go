package caster

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// recordedSeek is a seek of the real LG, 2026-12-22: what it said it was doing and where, in seconds
// from when the command returned.
type recordedSeek struct {
	To   float64
	Took float64
	Said [][3]any
}

// said is what a TV says at x seconds from when it took a seek.
type said func(x float64) (state string, at float64)

// recordedSeeks are ten seeks both ways, and a prev.
func recordedSeeks(t *testing.T) []recordedSeek {
	t.Helper()
	b, err := os.ReadFile("testdata/lg-seeks.json")
	if err != nil {
		t.Fatal(err)
	}
	var seeks []recordedSeek
	if err := json.Unmarshal(b, &seeks); err != nil || len(seeks) != 11 {
		t.Fatalf("%d seeks: %v", len(seeks), err)
	}
	return seeks
}

// said is what it said there: between two answers, its seconds go by evenly.
func (r recordedSeek) said(x float64) (string, float64) {
	at := func(i int) (float64, string, float64) {
		return r.Said[i][0].(float64), r.Said[i][1].(string), r.Said[i][2].(float64)
	}
	_, state, pos := at(0)
	for i := range r.Said {
		when, s, p := at(i)
		if when > x {
			if was, _, _ := at(max(i-1, 0)); s == state && p > pos && p < pos+5 {
				pos += math.Floor((x-was)/(when-was)*(p-pos) + 0.5)
			}
			break
		}
		state, pos = s, p
	}
	return state, pos
}

// late is a TV whose clock goes on so long after a seek from there to there, giving the old place
// for so long first.
func late(from, to, lag, stale float64) said {
	return func(x float64) (string, float64) {
		if x < stale {
			return "PLAYING", math.Floor(from + x + 1e-9)
		}
		return "PLAYING", to + math.Floor(max(0, x-lag)+1e-9)
	}
}

// follower is the queue's player or a broadcast's TV that has just taken a seek.
type follower struct {
	pass  func(time.Duration)
	look  func()
	shows func() float64
	sure  func() float64
	said  func() float64 // where the TV said it was at the last look
	doing func() string
	do    func(cmd string) // pause, resume, or seek and where
	told  func() float64   // where the TV was last told to go
}

// lastSeek is where a TV was last told to go.
func lastSeek(tv *stage) float64 {
	to := math.NaN()
	for _, s := range tv.told {
		fmt.Sscanf(s, "seek %g", &to)
	}
	return to
}

var followers = []struct {
	name string
	at   func(t *testing.T, kind string, from, to float64, says said) follower
}{
	{"queue", func(t *testing.T, kind string, from, to float64, says said) follower {
		k := newTable(t)
		tv := playingTo12(t, k, kind)
		k.after(graceLoad)
		tv.length, k.on.length, tv.at = 7200, 7200, from
		k.after(0)
		k.after(time.Second)
		tv.at++
		k.after(0)
		k.do("seek", nil, fmt.Sprint(to))
		began := k.clock
		return follower{
			pass: func(d time.Duration) { k.clock = k.clock.Add(d) },
			look: func() {
				tv.say.state, tv.at = says(k.clock.Sub(began).Seconds())
				tv.unknown = math.IsNaN(tv.at)
				k.after(0)
			},
			shows: func() float64 { return float64(k.shows()) }, sure: k.sure, said: func() float64 { return tv.at }, doing: func() string { return k.state },
			do:   func(cmd string) { k.do(strings.Fields(cmd)[0], nil, strings.Fields(cmd)[1:]...) },
			told: func() float64 { return lastSeek(tv) }}
	}},
	{"broadcast", func(t *testing.T, kind string, from, to float64, says said) follower {
		now := time.Unix(1_800_000_000, 0)
		g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {}, formats: map[bool]*format{false: {}},
			log: func(string, string) {}}
		screen := &stage{say: looked{state: "PLAYING"}, at: from, length: 7200}
		m := &member{g: g, tv: tv{screen: screen, lg: kind == "lg"}, kind: kind, via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 7200}, pos: memberPosition{at: from, seen: now}}
		g.members = []*member{m}
		m.look()
		now = now.Add(time.Second)
		screen.at++
		m.look()
		g.from, m.order.jump = to, true
		if err := m.catchUp(); err != nil {
			t.Fatal(err)
		}
		began := now
		return follower{
			pass: func(d time.Duration) { now = now.Add(d) },
			look: func() {
				screen.say.state, screen.at = says(now.Sub(began).Seconds())
				screen.unknown = math.IsNaN(screen.at)
				m.look()
			},
			shows: func() float64 { return math.Floor(m.shown()) }, sure: m.sure, said: func() float64 { return screen.at }, doing: func() string { return m.state },
			do: func(cmd string) {
				where, seek := strings.CutPrefix(cmd, "seek ")
				if by, _ := strconv.ParseFloat(where, 64); seek {
					if forward(where) {
						by += m.where()
					}
					g.from, m.order.jump = by, true
				} else {
					g.paused, g.pauses = cmd == "pause", g.pauses+1
				}
				if err := m.catchUp(); err != nil {
					t.Fatal(err)
				}
			},
			told: func() float64 { return lastSeek(screen) }}
	}},
}

// seekRun is how status went through a seek: for how long it was more than a second from the TV's
// own, once the TV said so; the longest it showed one; and the furthest it went back.
type seekRun struct{ off, stood, back float64 }

// throughSeek looks at the TV from first on, so far apart, for 8 s. The TV is there, or running, at from.
func throughSeek(t *testing.T, f follower, to float64, says said, from, first, apart float64) (r seekRun) {
	t.Helper()
	const step = 0.02
	last, since, next, trace := f.shows(), 0.0, first, ""
	if last != to {
		t.Fatalf("taken to %g: at %g", to, last)
	}
	for x := step; x < 8; x += step {
		f.pass(time.Duration(step * float64(time.Second)))
		looked := x >= next
		if looked {
			f.look()
			next += apart
			if sure, at := f.sure(), f.said(); sure != to && sure != at {
				t.Fatalf("at %.2f s what's kept goes by %g, the TV at %g", x, sure, at)
			}
		}
		_, tv := says(x)
		got := f.shows()
		if got != last || looked {
			trace += fmt.Sprintf(" %.2f:%g(%g)", x, got, tv)
		}
		if x >= from && math.Abs(got-tv) > 1 {
			r.off += step
		}
		r.back = max(r.back, last-got)
		if got != last {
			last, since = got, x
		}
		r.stood = max(r.stood, x-since)
	}
	if f.doing() != "playing" {
		t.Fatalf("it's %s", f.doing())
	}
	t.Logf("looks from %.2f, %.2f apart: %+v:%s", first, apart, r, trace)
	return r
}

// Through a seek, status goes by the TV as soon as its clock is seen to run from the new place, and
// comes into step with one that starts late (#666): it never goes back; the queue's is within a
// second of the TV's own, and shows none for longer than 1.5 s, or 1.6 when the LG itself showed one
// for longer. It may be two behind for a moment as the LG's jumps on two. A broadcast's changes at
// its looks as it plays, so it shows a second for two of them at times, and three behind a late LG.
func TestStatusComesIntoStepAfterASeek(t *testing.T) {
	type seek struct {
		name          string
		kind          string
		was, to, from float64
		says          said
		off, stood    float64 // at most
	}
	var seeks []seek
	for i, r := range recordedSeeks(t) {
		_, was := r.said(-9)
		seeks = append(seeks, seek{fmt.Sprintf("recorded %d, to %g", i+1, r.To), "lg", was, r.To, 0.5, r.said, 0.3, 1.62})
	}
	for _, lag := range []float64{0, 0.5, 0.9, 1.3, 1.5} {
		seeks = append(seeks, seek{fmt.Sprintf("%g s late", lag), "lg", 300, 100, 0, late(300, 100, lag, 0), 0.01, 1.52})
	}
	seeks = append(seeks, // two ahead of a later one for a moment, until its clock starts
		seek{"1.9 s late", "lg", 300, 100, 0, late(300, 100, 1.9, 0), 0.46, 1.52},
		seek{"2.5 s late", "lg", 300, 100, 0, late(300, 100, 2.5, 0), 1.9, 2.02},
		seek{"at once", "dlna", 300, 100, 0, late(300, 100, 0, 0), 0.01, 1.02},
		seek{"the old place first", "lg", 300, 100, 0.8, late(301, 100, 0.8, 0.8), 0.01, 1.52},
		seek{"the old place first, a little on", "lg", 103, 100, 1.5, late(104, 100, 0.8, 1.5), 0.01, 1.52},
		seek{"the old place first, a little back", "lg", 97, 100, 1.5, late(98, 100, 0.8, 1.5), 0.01, 1.52})
	for _, f := range followers {
		for _, s := range seeks {
			t.Run(f.name+", "+s.name, func(t *testing.T) {
				for tenth := range 10 {
					for _, apart := range []float64{1.0, 1.06, 1.2} {
						first := 0.06 + float64(tenth)/10
						off, stood := s.off, s.stood
						if f.name == "broadcast" {
							off, stood = max(0.9, s.off), max(2.7, s.stood+1.2)
						}
						if r := throughSeek(t, f.at(t, s.kind, s.was, s.to, s.says), s.to, s.says, s.from, first, apart); r.back > 0 || r.off > off || r.stood > stood {
							t.Errorf("looks from %.2f, %.2f apart: %+v, want no more than %g s off, %g s at one", first, apart, r, off, stood)
						}
					}
				}
			})
		}
	}
}

// What a PLAYING after a seek tells: that the TV's clock runs from the new place, or that it's there
// still. Nothing, where its old place may be by then, or further on than it can have played (#666).
func TestWhatATVSaysAfterASeek(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	one := taken{}.takes(100, 300, 301, now)
	back := taken{}.takes(100, 102, 103, now)
	on := taken{}.takes(100, 97, 98, now)
	resumed, near := resumedAt(100, now), resumedAt(1, now)
	after := resumed.takes(50, 100, 101, now)
	twice := taken{}.takes(400, 98, 99, now.Add(-2*time.Second)).takes(100, 400, 401, now)
	for _, tc := range []struct {
		name        string
		seek        taken
		after       time.Duration
		tv          float64
		runs, waits bool
	}{
		{"there", one, time.Second, 100, false, true},
		{"there, to a fraction", taken{}.takes(100.4, 300, 301, now), time.Second, 100, false, true},
		{"a second on", one, 500 * time.Millisecond, 101, true, false},
		{"three on, in two", one, 2 * time.Second, 103, true, false},
		{"four on, in two", one, 2 * time.Second, 104, false, false},
		{"before it", one, time.Second, 99, false, false},
		{"its old place", one, 2 * time.Second, 303, false, false},
		{"a little back: past it, and before the old one", back, 900 * time.Millisecond, 100, false, true},
		{"a little back: the old one, or not", back, time.Second, 101, false, false},
		{"a little on: there, and past the old one", on, 500 * time.Millisecond, 100, false, true},
		{"a little on: there, or the old one", on, time.Second, 100, false, false},
		{"a little on: past it, or the old one", on, 2 * time.Second, 101, false, false},
		{"resumed, there still", resumed, time.Second, 100, false, true},
		{"resumed, a second on", resumed, 500 * time.Millisecond, 101, true, false},
		{"resumed, two on in half of one", resumed, 500 * time.Millisecond, 102, false, false},
		{"resumed, and taken back: past it", after, time.Second, 51, true, false},
		{"resumed, and taken back: its old place", after, time.Second, 101, false, false},
		{"resumed near the start, a second on", near, time.Second, 2, true, false},
		{"resumed, a second back", resumed, time.Second, 99, false, false},
		{"there, or where it was two seeks ago", twice, time.Second, 101, false, false},
		{"past both", twice, 1500 * time.Millisecond, 103, false, false},
	} {
		if runs, waits := tc.seek.says(tc.tv, now.Add(tc.after)); runs != tc.runs || waits != tc.waits {
			t.Errorf("%s: at %g after %s: it runs %t, waits %t", tc.name, tc.tv, tc.after, runs, waits)
		}
	}
}

// finding is what a follower's TV says now.
type finding struct {
	state   string
	at      float64
	unknown bool
}

// afterSeek is a follower taken from 300 to 100, and what each look finds.
type afterSeek struct {
	t *testing.T
	follower
	says finding
}

func seekTo100(t *testing.T, i int, kind string) *afterSeek {
	t.Helper()
	a := &afterSeek{t: t, says: finding{"PLAYING", 100, false}}
	a.follower = followers[i].at(t, kind, 300, 100, func(float64) (string, float64) {
		if a.says.unknown {
			return a.says.state, math.NaN()
		}
		return a.says.state, a.says.at
	})
	return a
}

func (a *afterSeek) finds(after time.Duration, w finding) {
	a.pass(after)
	a.says = w
	a.look()
}

func (a *afterSeek) is(when string, shows, sure float64) {
	a.t.Helper()
	if a.shows() != shows || a.sure() != sure {
		a.t.Errorf("%s: at %g, and what's kept goes by %g; want %g and %g", when, a.shows(), a.sure(), shows, sure)
	}
}

// Once it's seen to run from the new place, a TV is believed in all: paused then, status goes to
// its second at its first word. After a resume, though, what it says waits again.
func TestATVSeenToRunAfterASeekIsBelieved(t *testing.T) {
	for i, f := range followers {
		t.Run(f.name, func(t *testing.T) {
			a := seekTo100(t, i, "dlna")
			a.finds(1500*time.Millisecond, finding{"PLAYING", 101, false})
			a.is("it runs", 101, 101)
			a.do("pause")
			a.finds(500*time.Millisecond, finding{"PAUSED_PLAYBACK", 102, false})
			a.is("paused, at its word", 102, 102)
			a.do("resume")
			a.finds(1200*time.Millisecond, finding{"PLAYING", 100, false})
			a.is("resumed, and it says where it was", 103, 102)

			a = seekTo100(t, i, "dlna")
			a.pass(time.Second)
			a.do("pause")
			a.pass(10 * time.Second)
			a.do("resume")
			a.finds(time.Second, finding{"PLAYING", 107, false})
			a.is("paused before it was seen to run, and resumed", 102, 100)

			a = seekTo100(t, i, "dlna")
			a.finds(1500*time.Millisecond, finding{"PLAYING", 101, false})
			for s := 102.0; s < 120; s++ {
				a.finds(time.Second, finding{"PLAYING", s, false})
			}
			a.do("seek 130")
			a.finds(1500*time.Millisecond, finding{"PLAYING", 132, false})
			a.is("another seek, long after", 132, 132)
		})
	}
}

// A second ahead of a TV whose clock started late, status counts on slowly. Paused then it stays,
// on the TV's own remote too, and resumed or taken elsewhere it counts at full speed again. If that
// clock stops instead, it goes back a second at most.
func TestWhatEndsAnEasedCount(t *testing.T) {
	for i, f := range followers {
		t.Run(f.name, func(t *testing.T) {
			eased := func() *afterSeek {
				a := seekTo100(t, i, "lg")
				a.finds(1400*time.Millisecond, finding{"PLAYING", 100, false})
				a.finds(time.Second, finding{"PLAYING", 100, false})
				a.finds(time.Second, finding{"PLAYING", 101, false})
				a.pass(300 * time.Millisecond)
				a.is("eased", 102, 101)
				return a
			}
			a := eased()
			a.do("pause")
			a.is("paused", 102, 101)
			a.pass(10 * time.Second)
			a.is("paused for a while", 102, 101)
			a.do("resume")
			before := a.shows()
			a.pass(4 * time.Second)
			a.is("resumed, 4 s on", before+4, 101)

			a = eased()
			a.do("seek 200")
			a.pass(4600 * time.Millisecond)
			a.is("taken elsewhere, 4.6 s on", 204, 200)

			a = eased()
			a.finds(700*time.Millisecond, finding{"PAUSED_PLAYBACK", 0, true})
			a.is("paused on its own remote, not saying where", 103, 101)

			a = eased()
			least := a.shows()
			for range 10 {
				a.finds(time.Second, finding{"PLAYING", 101, false})
				if got := a.shows(); got < least-1 || got > 103 {
					t.Fatalf("its clock stopped at 101: status at %g, from %g", got, least)
				} else {
					least = max(least, got)
				}
			}
			a.is("its clock stopped", 102, 101)
		})
	}
}
