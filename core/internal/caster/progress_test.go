package caster

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

func TestPlayingStreamWithFrozenClock(t *testing.T) {
	k := newTable(t)
	streaming(k, 0)
	tv := k.tvs["192.0.2.1"]
	k.do("play", on("192.0.2.1"), k.film("old.mp4"))
	k.settle()
	tv.say, tv.at = looked{state: "PLAYING"}, 1
	read := pulling(t, tv.last.url)
	for range 22 {
		k.second(read)
	}
	if !k.stuck || k.at < 15 || k.at > 24 {
		t.Errorf("playing with flowing conversion and frozen clock: position %g, local estimate %v", k.at, k.stuck)
	}
	k.do("seek", nil, "120")
	tv.say, tv.at = looked{state: "PLAYING"}, 1
	read = pulling(t, tv.last.url)
	for range 22 {
		k.second(read)
	}
	if !k.stuck || k.at < 135 || k.at > 144 {
		t.Errorf("position after a stream jump: %g, local estimate %v", k.at, k.stuck)
	}
	// A real clock that resumes should replace the estimate.
	tv.at = 25
	k.second(read)
	if k.stuck || k.at != 145 {
		t.Errorf("resumed TV clock: %g, local estimate %v", k.at, k.stuck)
	}
}

func TestBroadcastPlayingStreamWithFrozenClock(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	fetch := &Fetch{First: now, Last: now, Bytes: 1}
	sent := &Sent{fetches: map[string]*Fetch{flowFixtureIP: fetch}}
	g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(),
		formats: map[bool]*format{false: {sent: sent}}, changed: func() {}}
	screen := &stage{say: looked{state: "PLAYING"}, at: 1}
	m := &member{g: g, tv: tv{screen: screen}, state: "playing", mode: "stream",
		at: 1, seen: now, length: 600, ips: []string{flowFixtureIP}}
	for range 22 {
		now = now.Add(time.Second)
		fetch.Last, fetch.Bytes = now, fetch.Bytes+1024
		m.look()
	}
	if !m.stuck || m.at < 15 || m.at > 24 {
		t.Errorf("broadcast receiver with frozen clock: position %g, local estimate %v", m.at, m.stuck)
	}
	before := m.at
	now = now.Add(20 * time.Second)
	m.look()
	if m.positionTrusted(now) || m.at > before+flowGap.Seconds() {
		t.Errorf("stalled broadcast stream remained trusted: %g after %g", m.at, before)
	}
}

func TestQueueStatusFollowsNewVideoClockDuringLoadGrace(t *testing.T) {
	k := newTable(t)
	tv := k.plays(on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"), k.film("c.mp4"), k.film("d.mp4"))
	check := func(title string, index int) {
		t.Helper()
		k.settle()
		tv.say, tv.at, tv.length = looked{state: "PLAYING"}, 1, 123
		k.after(time.Second)
		tv.at = 2
		k.after(time.Second)
		st := k.Status().State
		var textOut bytes.Buffer
		(&command{stdout: &textOut}).printStatus(st)
		if text(st.Get("title")) != title || number(st.Get("index")) != float64(index) ||
			number(st.Get("position")) != 2 || number(st.Get("duration")) != 600 ||
			!strings.HasPrefix(textOut.String(), "playing  0:02 / 10:00\n") {
			t.Errorf("status after loading %s: %s", title, textOut.String())
		}
		k.after(graceLoad + time.Second)
		if k.length != 123 {
			t.Errorf("duration after load grace: %g, want 123", k.length)
		}
	}
	k.do("next", nil)
	check("b.mp4", 1)
	k.do("prev", nil)
	check("a.mp4", 0)
	k.do("jump", nil, "3")
	check("c.mp4", 2)
	tv.at = 123
	k.after(graceLoad + time.Second)
	k.stopsBy(tv, "FINISHED")
	check("d.mp4", 3)
}

func TestLoadGraceRejectsThePreviousVideosClock(t *testing.T) {
	for _, state := range []string{"PLAYING", "TRANSITIONING"} {
		t.Run(state, func(t *testing.T) {
			k := newTable(t)
			tv := k.plays(on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
			k.do("next", nil)
			k.settle()
			tv.say, tv.at = looked{state: "PLAYING"}, 300
			k.after(time.Second)
			tv.say, tv.at = looked{state: state}, 301
			k.after(time.Second)
			if k.at != 0 {
				t.Errorf("accepted the previous video's position: %g", k.at)
			}
			tv.at = 0
			k.after(time.Second)
			tv.at = 1
			k.after(time.Second)
			if k.at != 1 {
				t.Errorf("did not follow the new video's clock: %g", k.at)
			}
		})
	}
}

// An LG told to play the next video in the queue says STOPPED, then for a moment still PLAYING
// for the video before, at 0:00, before it says STOPPED and TRANSITIONING as it loads (#629).
// That PLAYING isn't the new video playing: cast status says starting until the TV's new clock
// runs, then follows it.
func TestAStalePlayingAfterALoadIsntTheNewVideo(t *testing.T) {
	k := newTable(t)
	k.finder.kind = func(string) string { return "lg" }
	k.do("play", on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "TRANSITIONING"}
	k.after(time.Second)
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("playing", "")
	for _, move := range []string{"next", "prev"} {
		k.do(move, nil)
		k.settle()
		for _, say := range []struct {
			state string
			at    float64
		}{{"STOPPED", 0}, {"PLAYING", 0}, {"STOPPED", 0}, {"TRANSITIONING", 0}, {"TRANSITIONING", 0}, {"TRANSITIONING", 1}} {
			tv.say, tv.at = looked{state: say.state}, say.at
			k.after(time.Second)
			if k.state != "starting" {
				t.Fatalf("after %s, the TV saying %s at %g: %s at %g", move, say.state, say.at, k.state, k.at)
			}
		}
		tv.say, tv.at = looked{state: "PLAYING"}, 3
		k.after(time.Second)
		if k.state != "playing" || k.at != 3 {
			t.Errorf("after %s, the TV playing at 3: %s at %g", move, k.state, k.at)
		}
		for want := 4.0; want <= 6; want++ {
			tv.at = want
			k.after(time.Second)
			if k.at != want {
				t.Errorf("after %s: at %g, the TV at %g", move, k.at, want)
			}
		}
	}
}

// An LG that doesn't say it loads, but plays at once, plays once its clock runs; one whose clock
// stands still too, once it has said PLAYING for stillPlaying. Another DLNA TV's PLAYING, or a
// Cast device's, is its own at once.
func TestPlayingTVsThatDontSayTheyLoad(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  string
		opts  *py.Object
		ticks bool
		looks int // that say PLAYING before it plays
	}{{"an LG, its clock running", "lg", on("192.0.2.1"), true, 2}, {"an LG, its clock standing", "lg", on("192.0.2.1"), false, 3},
		{"another DLNA TV", "dlna", on("192.0.2.1"), false, 1}, {"a Cast device", "lg", cast(on("192.0.2.1")), false, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTable(t)
			k.finder.kind = func(string) string { return tc.kind }
			k.do("play", tc.opts, k.film("a.mp4"))
			k.settle()
			tv := k.tvs["192.0.2.1"]
			tv.say = looked{state: "PLAYING"}
			for look := 1; look <= tc.looks; look++ {
				if look > 1 && tc.ticks {
					tv.at++
				}
				k.after(time.Second)
				if plays := k.state == "playing"; plays != (look == tc.looks) {
					t.Fatalf("look %d: %s", look, k.state)
				}
			}
		})
	}
}

// A TV slow to say where it is doesn't stop the clock cast status shows: it goes on from where
// the TV said it was, halfway through its answer, until the next look says, up to runOn; and
// not for a clock that stands, or a pause (#629). After a jump it goes on from there, as the TV
// plays on, though the TV isn't believed for graceSeek (#645).
func TestStatusGoesOnWhileTheTVIsSlowToAnswer(t *testing.T) {
	k := newTable(t)
	tv := k.plays(on("192.0.2.1"), k.film("a.mp4"))
	tv.slow = 2 * time.Second
	position := func(later time.Duration) float64 {
		t.Helper()
		st := k.Status()
		return number(st.as(k.clock.Add(later)).Get("position"))
	}
	tv.at = 10
	k.after(time.Second)
	for _, c := range []struct {
		later time.Duration
		want  float64
	}{{0, 11}, {1500 * time.Millisecond, 12}, {3 * time.Second, 14}, {time.Minute, 15}} {
		if got := position(c.later); got != c.want {
			t.Errorf("%s after the TV said 10, 2 s to say it: at %g, want %g", c.later, got, c.want)
		}
	}
	tv.length, k.length = 13, 13
	if got := position(time.Minute); got != 13 {
		t.Errorf("past the end: %g", got)
	}
	tv.length, k.length = 600, 600
	k.after(time.Second) // still at 10: its clock stands
	if got := position(3 * time.Second); got != 10 {
		t.Errorf("a clock that stands went on: %g", got)
	}
	tv.at = 12
	k.after(time.Second)
	k.do("seek", nil, "100")
	if got := position(3 * time.Second); got != 103 {
		t.Errorf("3 s after a jump to 100: %g", got)
	}
	k.after(graceSeek + time.Second) // the TV has taken it
	tv.at = 106
	k.after(time.Second)
	k.do("pause", nil)
	if got := position(3 * time.Second); k.state != "paused" || got != 106 {
		t.Errorf("paused: %s at %g", k.state, got)
	}
}

// A TV whose clock runs while it says TRANSITIONING plays from where it said it was when asked:
// halfway through a slow answer, as for a PLAYING, not from before it was asked (#629).
func TestATransitioningTVsClockIsReadHalfwayThroughItsAnswer(t *testing.T) {
	k := newTable(t)
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "TRANSITIONING"}
	tv.slow = 2 * time.Second
	for at := 0.0; k.state != "playing"; at++ {
		if at > 3 {
			t.Fatalf("never played: %s", k.state)
		}
		tv.at = at
		k.after(time.Second)
	}
	// It said 2, and took 2 s to: it was at 2 a second ago
	st := k.Status()
	if got := number(st.as(k.clock).Get("position")); got != 3 {
		t.Errorf("at %g as it plays, not 3", got)
	}
}

// A TV that says it has paused, while the caster still waits for the load to settle, stands
// still in status: where it was isn't run on (#629).
func TestAPauseInTheLoadGraceStandsStill(t *testing.T) {
	k := newTable(t)
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	tv.at = 1
	k.after(time.Second)
	if st := k.Status(); k.state != "playing" || st.runs.IsZero() || !k.clock.Before(k.graceEnd) {
		t.Fatalf("not playing on in the load grace: %s, from %v, grace to %v at %v", k.state, st.runs, k.graceEnd, k.clock)
	}
	tv.say.state = "PAUSED_PLAYBACK"
	k.after(time.Second)
	st := k.Status()
	if now, later := number(st.as(k.clock).Get("position")), number(st.as(k.clock.Add(3*time.Second)).Get("position")); later != now {
		t.Errorf("paused at %g, yet status went on to %g", now, later)
	}
}

// Where a seek by so much, or prev, goes from is where status says it is: while the TV is slow to
// say, both run on from its last answer (#629).
func TestNavigationGoesFromWhereStatusSays(t *testing.T) {
	k := newTable(t)
	tv := k.plays(on("192.0.2.1"), k.film("a.mp4"))
	tv.slow = 2 * time.Second
	tv.at = 9
	k.after(time.Second)
	tv.at = 10
	k.after(time.Second)
	st := k.Status()
	at := number(st.as(k.clock).Get("position"))
	if at != 11 {
		t.Fatalf("status at %g, not 11", at)
	}
	tv.told = nil
	k.do("prev", nil) // over 10 s in: it starts over, as status says
	k.told(tv, "seek 0")
	k.after(graceSeek + time.Second)
	tv.at = 20
	k.after(time.Second)
	k.after(time.Second) // 21 a second ago, at 22 now
	tv.at = 21
	k.after(time.Second)
	st = k.Status()
	at = number(st.as(k.clock).Get("position"))
	tv.told = nil
	k.do("seek", nil, "+10")
	k.told(tv, fmt.Sprint("seek ", at+10))
}

// An LG that has played a video before loads it again another way (#636): it says STOPPED, then
// PLAYING at once, and its clock says 0:00 for some 7 s as it plays. Cast status counts on from
// when that PLAYING is believed (stillPlaying after it), up to standsFor, until its clock moves:
// then it goes by the TV's again. A look it doesn't answer doesn't stop it; a seek by so much
// goes from there, and a pause stands where status said, though the TV says 0:00 as it's paused,
// and goes on from there.
func TestAnLGsStandingClockAfterALoadRunsOn(t *testing.T) {
	for _, tc := range []string{"its clock moves", "its clock stands too long", "a seek", "a pause", "a look with no answer", "a look that doesn't say where"} {
		t.Run(tc, func(t *testing.T) {
			k := newTable(t)
			k.finder.kind = func(string) string { return "lg" }
			k.do("play", on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
			k.settle()
			tv := k.tvs["192.0.2.1"]
			tv.say = looked{state: "TRANSITIONING"}
			k.after(time.Second)
			tv.say = looked{state: "PLAYING"}
			k.after(time.Second)
			k.is("playing", "")
			position := func() float64 { st := k.Status(); return number(st.as(k.clock).Get("position")) }
			k.do("next", nil)
			k.settle()
			tv.say, tv.at = looked{state: "STOPPED"}, 0
			k.after(time.Second)
			tv.say = looked{state: "PLAYING"}
			k.after(time.Second) // it first says PLAYING: 0 s
			for s := 1.0; s <= 12; s++ {
				if tc == "its clock moves" && s >= 7 {
					tv.at = s - 3 // what it says goes: 4 at 7 s, as status said 5
				}
				if tc == "a look with no answer" {
					tv.say.state = map[bool]string{true: "?", false: "PLAYING"}[s == 5]
				}
				tv.unknown = tc == "a look that doesn't say where" && s == 5 // PLAYING, its position not read
				k.after(time.Second)
				switch {
				case s < 2:
					k.is("starting", "Starting on the TV…")
					continue
				case tc == "a seek" && s == 5:
					tv.told = nil
					k.do("seek", nil, "+10")
					k.told(tv, "seek 13")
					return
				case tc == "a pause" && s == 5:
					k.do("pause", nil)
					if got := position(); k.state != "paused" || got != 3 {
						t.Errorf("paused at 5 s: %s at %g", k.state, got)
					}
					// its clock still says 0:00, paused, past the time a TV still says what
					// it did before: that isn't where it is
					tv.say = looked{state: "PAUSED_PLAYBACK"}
					for range 3 {
						k.after(graceSeek)
						if got := position(); k.state != "paused" || got != 3 {
							t.Errorf("paused, the TV at 0:00: %s at %g", k.state, got)
						}
					}
					k.do("resume", nil)
					for at := 4.0; at <= 5; at++ { // it goes on from there, its clock standing
						// though its first look still says it's paused, as the resume's grace allows
						tv.say = looked{state: map[bool]string{true: "PAUSED_PLAYBACK", false: "PLAYING"}[at == 4]}
						k.after(time.Second)
						if got := position(); k.state != "playing" || got != at {
							t.Errorf("resumed, the TV at 0:00: %s at %g, want %g", k.state, got, at)
						}
					}
					tv.at = 9 // what it says goes again, once it has taken the resume
					k.after(3 * time.Second)
					if got := position(); got != 9 {
						t.Errorf("resumed, the TV at 9: %g", got)
					}
					return
				}
				want := s - stillPlaying.Seconds() // from when its PLAYING was believed
				switch {
				case tc == "its clock moves" && s >= 7:
					want = s - 3
				case tc == "its clock stands too long" && s > (stillPlaying+standsFor).Seconds():
					want = 0 // what it says goes, once that's too long
				}
				if got := position(); k.state != "playing" || got != want {
					t.Errorf("%g s after the TV first said PLAYING, at 0:00 (%g): %s at %g, want %g", s, tv.at, k.state, got, want)
				}
				if tc == "its clock moves" && s == 7 { // the hand-over runs on from that look, too
					if st := k.Status(); number(st.as(k.clock.Add(1500*time.Millisecond)).Get("position")) != 5 {
						t.Errorf("1.5 s after the TV's clock said 4: %v", st.as(k.clock.Add(1500*time.Millisecond)).Get("position"))
					}
				}
				if (tc == "a look with no answer" || tc == "a look that doesn't say where") && s == 6 {
					return
				}
			}
		})
	}
}

// Only an LG's standing clock runs on so: another DLNA TV's PLAYING at 0:00 plays at once, and
// stands at 0:00 in status as the TV does (#636).
func TestAnotherTVsStandingClockStands(t *testing.T) {
	k := newTable(t)
	k.finder.kind = func(string) string { return "dlna" }
	tv := k.plays(on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
	k.do("next", nil)
	k.settle()
	tv.say, tv.at = looked{state: "PLAYING"}, 0
	k.after(time.Second)
	k.is("playing", "")
	for range 4 {
		k.after(time.Second)
		if st := k.Status(); number(st.as(k.clock).Get("position")) != 0 {
			t.Fatalf("a DLNA TV at 0:00 went on to %v", st.as(k.clock).Get("position"))
		}
	}
}

// A conversion loaded on an LG that has played it before (a seek in it, say) stands at 0:00 too:
// status counts on from its first PLAYING, not from where the stream's reads say once its clock
// has stood still for 5 s (#636).
func TestAnLGsStandingClockRunsOnInAStream(t *testing.T) {
	k := newTable(t)
	k.finder.kind = func(string) string { return "lg" }
	streaming(k, 0)
	tv := k.tvs["192.0.2.1"]
	k.do("play", on("192.0.2.1"), k.film("old.mp4"))
	k.settle()
	if k.mode != "stream" {
		t.Fatal("it's", k.mode)
	}
	read := pulling(t, tv.last.url)
	tv.say, tv.at = looked{state: "STOPPED"}, 0
	k.second(read)
	tv.say = looked{state: "PLAYING"}
	k.second(read) // it first says PLAYING: 0 s
	for s := 1.0; s <= 10; s++ {
		k.second(read)
		if s < 2 {
			continue
		}
		st := k.Status()
		if got := number(st.as(k.clock).Get("position")); k.state != "playing" || got != s-stillPlaying.Seconds() {
			t.Errorf("%g s after the TV first said PLAYING, at 0:00: %s at %g", s, k.state, got)
		}
	}
}

// An LG's first load says TRANSITIONING, then PLAYING: one at 0:00 then is where it is, as a TV
// that buffers is, and status doesn't count on from it (#636).
func TestAnLGsFirstLoadAtZeroStands(t *testing.T) {
	k := newTable(t)
	k.finder.kind = func(string) string { return "lg" }
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "TRANSITIONING"}
	k.after(time.Second)
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("playing", "")
	for range 4 {
		k.after(time.Second)
		if st := k.Status(); number(st.as(k.clock).Get("position")) != 0 {
			t.Fatalf("an LG's first load at 0:00 went on to %v", st.as(k.clock).Get("position"))
		}
	}
}

// standIn has the table play two videos on an LG, then the second, which the TV has played
// before: it says STOPPED for a second, then PLAYING at 0:00 (#636). It returns once the TV has
// first said so.
func standIn(t *testing.T, k *table) *stage {
	t.Helper()
	k.finder.kind = func(string) string { return "lg" }
	k.do("play", on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "TRANSITIONING"}
	k.after(time.Second)
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("playing", "")
	k.do("next", nil)
	k.settle()
	tv.say, tv.at = looked{state: "STOPPED"}, 0
	k.after(time.Second)
	tv.say = looked{state: "PLAYING"}
	return tv
}

// The real LG's numbers (#636): after a load of a video it has played, it says STOPPED for 1 s,
// then PLAYING, its clock at 0:00 for 7 s from then, then 4, 5, 6 (its DLNA clock lags the
// picture). Read each half second, cast status never steps back more than 1 s, nor jumps on more
// than 1 s.
func TestAnLGsStandOnTheRealNumbers(t *testing.T) {
	k := newTable(t)
	tv := standIn(t, k)
	var read []string
	last, off := 0.0, false
	for half := 0; half <= 30; half++ {
		s := float64(half) / 2 // since the TV first said PLAYING
		if s >= 7 {
			tv.at = math.Floor(s) - 3
		}
		k.after(500 * time.Millisecond) // (the first: it first says PLAYING)
		st := k.Status()
		got := number(st.as(k.clock).Get("position"))
		read = append(read, fmt.Sprintf("%g at %gs (the TV: %g)", got, s, tv.at))
		if got < last-1 || got > last+1 {
			off = true
		}
		last = got
	}
	if k.state != "playing" || last != 12 {
		off = true
	}
	if off {
		t.Errorf("status stepped back or jumped, or didn't end at the TV's 12: %s", strings.Join(read, ", "))
	}
}

// A stand ends on a look that finds the TV stopped: status then goes by the TV's clock, and
// doesn't count on again from the PLAYING (#636).
func TestAnLGsStandEndsOnAnotherState(t *testing.T) {
	for _, state := range []string{"STOPPED", "NO_MEDIA_PRESENT"} {
		t.Run(state, func(t *testing.T) {
			k := newTable(t)
			tv := standIn(t, k)
			k.after(time.Second) // it first says PLAYING: 0 s
			position := func() float64 { st := k.Status(); return number(st.as(k.clock).Get("position")) }
			for range 4 {
				k.after(time.Second)
			}
			if got := position(); k.state != "playing" || got != 2 {
				t.Fatalf("4 s after the TV first said PLAYING, at 0:00: %s at %g", k.state, got)
			}
			tv.say = looked{state: state}
			k.after(time.Second)
			tv.say = looked{state: "PLAYING"}
			for s := 6; s <= 7; s++ {
				k.after(time.Second)
				if got := position(); got != 0 {
					t.Errorf("%d s after the TV first said PLAYING, once it said %s: at %g, not the TV's 0", s, state, got)
				}
			}
		})
	}
}

// Paused in a stand, status holds where it said, though the TV's clock says 0:00; once the TV's
// clock comes to there, what it says goes again, as it's moved from its own remote say (#636).
func TestAPauseInAStandGoesByTheTVOnceItCatchesUp(t *testing.T) {
	k := newTable(t)
	tv := standIn(t, k)
	k.after(time.Second) // it first says PLAYING: 0 s
	position := func() float64 { st := k.Status(); return number(st.as(k.clock).Get("position")) }
	for range 5 {
		k.after(time.Second)
	}
	k.do("pause", nil)
	tv.say = looked{state: "PAUSED_PLAYBACK"}
	k.after(graceSeek + time.Second)
	if got := position(); k.state != "paused" || got != 3 {
		t.Fatalf("paused at 3, the TV at 0:00: %s at %g", k.state, got)
	}
	tv.at = 3 // it has caught up
	k.after(time.Second)
	tv.at = 1 // then it's taken back
	k.after(time.Second)
	if got := position(); k.state != "paused" || got != 1 {
		t.Errorf("paused, the TV's clock caught up and then at 1: %s at %g", k.state, got)
	}
}

// A TV that says nothing at all of its state isn't loading (#639).
func TestNoStateIsntLoading(t *testing.T) {
	if loading("") {
		t.Error(`"" counts as loading`)
	}
}

// Watchers are told where it is as status counts on in a stand, once a look, not the TV's 0:00;
// a client's status still counts on from the stand's start between looks (#636).
func TestAStandIsPublishedAsItCounts(t *testing.T) {
	k := newTable(t)
	standIn(t, k)
	k.after(time.Second) // it first says PLAYING: 0 s
	for range 5 {
		k.after(time.Second)
	}
	st := k.Status()
	if got := number(st.State.Get("position")); got != 3 {
		t.Errorf("5 s after the TV first said PLAYING, at 0:00: watchers are told %g, want 3", got)
	}
	if got := number(st.as(k.clock.Add(1500 * time.Millisecond)).Get("position")); got != 4 {
		t.Errorf("1.5 s later, a client is told %g, want 4", got)
	}
}

// Watchers are told where it is as status counts on through a seek's or a resume's grace, a
// look at a time, not where the seek took it or the resume went on from (#645).
func TestASeeksOrResumesGraceIsPublishedAsItCounts(t *testing.T) {
	for _, c := range []struct {
		kind  string
		seek  bool
		after float64 // where watchers are told it is 3 s on
	}{{"lg", true, 122}, {"dlna", true, 123}, {"lg", false, 15}, {"dlna", false, 15}} {
		t.Run(fmt.Sprint(c.kind, map[bool]string{true: " seek", false: " resume"}[c.seek]), func(t *testing.T) {
			k := newTable(t)
			if c.seek {
				seekPlaying(t, k, c.kind, 120)
			} else {
				playingTo12(t, k, c.kind)
				k.do("pause", nil)
				k.after(graceSeek + time.Second)
				k.do("resume", nil)
				k.tvs["192.0.2.1"].say = looked{state: "PLAYING"}
			}
			for range 3 {
				k.after(time.Second)
			}
			if got := number(k.Status().State.Get("position")); got != c.after {
				t.Errorf("3 s on: watchers are told %g, want %g", got, c.after)
			}
		})
	}
}

// seekPlaying has the table play a video on a TV of this kind, its clock running to 12 s, then
// seek to `to`. It returns once the TV has taken the seek.
func seekPlaying(t *testing.T, k *table, kind string, to float64) *stage {
	t.Helper()
	tv := playingTo12(t, k, kind)
	k.do("seek", nil, fmt.Sprint(to))
	k.told(tv, fmt.Sprint("seek ", to))
	return tv
}

// playingTo12 has the table play a video on a TV of this kind, its clock running to 12 s.
func playingTo12(t *testing.T, k *table, kind string) *stage {
	t.Helper()
	k.finder.kind = func(string) string { return kind }
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "TRANSITIONING"}
	k.after(time.Second)
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("playing", "")
	for at := 1.0; at <= 12; at++ {
		tv.at = at
		k.after(time.Second)
	}
	tv.told = nil
	return tv
}

// steady says what's wrong with readings of status a quarter second apart: a step back of more
// than 1 s, a jump on of more than 1 s, or the same position for more than 1.5 s (#645).
func steady(read []float64) string {
	same := 0
	for i := 1; i < len(read); i++ {
		switch {
		case read[i] < read[i-1]-1:
			return fmt.Sprintf("back from %g to %g", read[i-1], read[i])
		case read[i] > read[i-1]+1:
			return fmt.Sprintf("on from %g to %g", read[i-1], read[i])
		case read[i] == read[i-1]:
			if same++; same >= 6 {
				return fmt.Sprintf("at %g for %g s", read[i], float64(same+1)/4)
			}
		default:
			same = 0
		}
	}
	return ""
}

// After a seek a playing TV takes, status goes on from where it was taken, though for graceSeek
// it doesn't believe what the TV says (a TV still says what it did before), then goes over to
// the TV's clock (#645). Before, it stood at the target for the grace while the TV played on.
// On the real LG's numbers, its clock goes on 1.5 s after it took the seek; another's at once,
// as their simulators' do. Looked at and read each quarter second, status never steps back
// more than 1 s, never jumps on more than 1 s, and never stands for more than about 1 s.
func TestStatusGoesOnThroughASeeksGrace(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		for _, to := range []float64{0, 120} {
			t.Run(fmt.Sprint(kind, " to ", to), func(t *testing.T) {
				k := newTable(t)
				tv := seekPlaying(t, k, kind, to)
				lag := map[string]float64{"lg": 1.5, "dlna": 0}[kind]
				var read []float64
				var said []string
				for quarter := 1; quarter <= 48; quarter++ {
					s := float64(quarter) / 4 // since the TV took the seek
					tv.at = to + math.Floor(max(0, s-lag))
					k.after(250 * time.Millisecond)
					st := k.Status()
					got := number(st.as(k.clock).Get("position"))
					read, said = append(read, got), append(said, fmt.Sprintf("%g at %gs (the TV: %g)", got, s, tv.at))
				}
				wrong := steady(read)
				if end := read[len(read)-1]; wrong == "" && (k.state != "playing" || end != tv.at) {
					wrong = fmt.Sprintf("%s at %g, not the TV's %g", k.state, end, tv.at)
				}
				if wrong != "" {
					t.Errorf("%s: %s", wrong, strings.Join(said, ", "))
				}
			})
		}
	}
}

// After a seek's grace, a look that says PLAYING but not where it is (a GetPositionInfo that
// failed, or a reply without one) doesn't take status back to where the seek took it: it counts
// on, up to seekRunsFor, as for a broadcast (#645).
func TestASeeksCountGoesOnThroughALookWithNoPosition(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		t.Run(kind, func(t *testing.T) {
			k := newTable(t)
			tv := seekPlaying(t, k, kind, 120)
			tv.unknown = true
			var read []float64
			var said []string
			for quarter := 1; quarter <= 40; quarter++ {
				k.after(250 * time.Millisecond)
				st := k.Status()
				got := number(st.as(k.clock).Get("position"))
				read, said = append(read, got), append(said, fmt.Sprintf("%g at %gs", got, float64(quarter)/4))
				if quarter > 1 && got < read[quarter-2] {
					t.Fatalf("back from %g to %g: %s", read[quarter-2], got, strings.Join(said, ", "))
				}
			}
			if wrong := steady(read[:22]); wrong != "" { // up to 5.5 s, before the count's cap
				t.Errorf("%s: %s", wrong, strings.Join(said, ", "))
			}
			if end := read[len(read)-1]; end != 126 {
				t.Errorf("10 s after the seek, with no position said: at %g, want the cap's 126: %s", end, strings.Join(said, ", "))
			}
		})
	}
}

// Through a seek's grace, a TV that doesn't answer doesn't stop status counting on, but it goes
// no further than seekRunsFor from where it was taken. Once the TV is believed again, a TV slow
// to answer runs on runOn, as before the seek (#645).
func TestASeeksCountGoesNoFurtherThanItsCap(t *testing.T) {
	k := newTable(t)
	tv := seekPlaying(t, k, "dlna", 120)
	tv.say = looked{state: "?"}
	for range 10 {
		k.after(time.Second)
	}
	if st := k.Status(); number(st.as(k.clock).Get("position")) != 126 { // the grace, and 2 s more
		t.Errorf("10 s after the seek, no answer: at %v, not 126", st.as(k.clock).Get("position"))
	}
	tv.say, tv.at = looked{state: "PLAYING"}, 130
	k.after(time.Second)
	if st := k.Status(); number(st.as(k.clock.Add(time.Minute)).Get("position")) != 130+runOn.Seconds() {
		t.Errorf("believed again at 130, a minute with no word: at %v, not %g", st.as(k.clock.Add(time.Minute)).Get("position"), 130+runOn.Seconds())
	}
}

// A pause in a seek's grace stops where status said, as in an LG's stand (#636), not at the
// target; once the TV is believed again, its clock goes (#645).
func TestAPauseInASeeksGraceStopsWhereStatusSaid(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		t.Run(kind, func(t *testing.T) {
			k := newTable(t)
			tv := seekPlaying(t, k, kind, 120)
			k.after(3 * time.Second)
			position := func() float64 { st := k.Status(); return number(st.as(k.clock).Get("position")) }
			want := math.Floor(123 - seekLag(kind == "lg").Seconds())
			k.do("pause", nil)
			if got := position(); k.state != "paused" || got != want {
				t.Fatalf("paused 3 s after the seek: %s at %g, want %g", k.state, got, want)
			}
			tv.at = want // where it was paused
			for range 3 {
				k.after(graceSeek)
				if got := position(); k.state != "paused" || got != want {
					t.Errorf("paused: %s at %g, want %g", k.state, got, want)
				}
			}
		})
	}
}

// A pause from the TV's own remote while an LG's clock stands at 0:00 after a load of a video it
// has played holds where status said, as a pause from beam does: the TV's 0:00 as it's paused
// isn't where it is (#645).
func TestARemotePauseInAStandHoldsWhereStatusSaid(t *testing.T) {
	k := newTable(t)
	tv := standIn(t, k)
	k.after(time.Second) // it first says PLAYING: 0 s
	for range 7 {        // past the load's grace
		k.after(time.Second)
	}
	position := func() float64 { st := k.Status(); return number(st.as(k.clock).Get("position")) }
	was := position()
	if k.state != "playing" || was < 4 {
		t.Fatalf("in the stand: %s at %g", k.state, was)
	}
	tv.say = looked{state: "PAUSED_PLAYBACK"} // from its own remote
	k.after(time.Second)
	paused := position()
	if k.state != "paused" || paused < was || paused > was+1 {
		t.Fatalf("paused from the remote at %g: %s at %g", was, k.state, paused)
	}
	for range 3 {
		k.after(graceSeek)
		if got := position(); k.state != "paused" || got != paused {
			t.Errorf("paused, the TV at 0:00: %s at %g, not %g", k.state, got, paused)
		}
	}
}

// A resume, like a seek, goes on from where it was paused through graceSeek, though the TV isn't
// believed then (a TV still says what it did before), then goes over to the TV's clock (#645).
// Before, it stood there for the grace while the TV played on. The real LG's clock goes on at
// once after a resume (2026-12-22, 3 rounds), as the other TVs' do. Looked at and read each
// quarter second, status never steps back more than 1 s, never jumps on more than 1 s, never
// stands for more than about 1 s, and is never ahead of the picture nor 1 s behind it.
func TestStatusGoesOnThroughAResumesGrace(t *testing.T) {
	for _, kind := range []string{"lg", "dlna"} {
		t.Run(kind, func(t *testing.T) {
			k := newTable(t)
			tv := playingTo12(t, k, kind)
			k.do("pause", nil)
			k.after(graceSeek + time.Second)
			if st := k.Status(); k.state != "paused" || number(st.as(k.clock).Get("position")) != 12 {
				got := number(st.as(k.clock).Get("position"))
				t.Fatalf("paused: %s at %g", k.state, got)
			}
			k.do("resume", nil)
			tv.say = looked{state: "PLAYING"}
			var read []float64
			var said []string
			for quarter := 1; quarter <= 48; quarter++ {
				s := float64(quarter) / 4 // since the resume
				tv.at = 12 + math.Floor(s)
				k.after(250 * time.Millisecond)
				st := k.Status()
				got := number(st.as(k.clock).Get("position"))
				read, said = append(read, got), append(said, fmt.Sprintf("%g at %gs (the TV: %g)", got, s, tv.at))
				if got > 12+s || got <= 12+s-1 {
					t.Errorf("%g s after the resume, at %g: the picture is at %g", s, got, 12+s)
				}
			}
			wrong := steady(read)
			if end := read[len(read)-1]; wrong == "" && (k.state != "playing" || end != tv.at) {
				wrong = fmt.Sprintf("%s at %g, not the TV's %g", k.state, end, tv.at)
			}
			if wrong != "" {
				t.Errorf("%s: %s", wrong, strings.Join(said, ", "))
			}
		})
	}
}
