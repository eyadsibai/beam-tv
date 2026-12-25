package caster

import (
	"slices"
	"strings"
	"testing"
	"time"
)

const heldRefused = "The TV didn't take the jump to 3:20"

// begun has the TV at 192.0.2.1 begin what it was given, from its start, and refuse to go elsewhere so many times.
func (k *table) begun(refuses int) *stage {
	k.t.Helper()
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.length, tv.noSeeks = 600, refuses
	tv.say = looked{state: "TRANSITIONING"}
	k.after(time.Second)
	k.is("starting", "Starting on the TV…")
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	return tv
}

// A jump that waited until the video plays, or the place to resume from, may be refused then. Status
// goes by the TV from there on, and says so; the log does too (#782).
func TestAHeldJumpTheTVRefuses(t *testing.T) {
	for _, kind := range []string{"dlna", "lg"} {
		for _, resumes := range []bool{false, true} {
			k := newTable(t)
			k.finder.kind = func(string) string { return kind }
			a := k.film("a.mp4")
			if resumes {
				k.positions.Remember(a, 200, 600)
			}
			k.do("play", on("192.0.2.1"), a)
			k.settle()
			if !resumes {
				k.do("seek", nil, "200")
			}
			tv := k.begun(3)
			for i := range 8 {
				k.is("playing", heldRefused)
				if got, _ := k.Status().State.Get("position").(int); got < i-1 || got > i+1 {
					t.Errorf("%s, resumes %t: the TV is at %v, status says %d", kind, resumes, tv.at, got)
				}
				tv.at = float64(i + 1)
				k.after(time.Second)
			}
			k.told(tv, "load", "seek 200", "seek 200", "seek 200")
			if got := k.Status().State.Get("resumed_from"); got != 0 {
				t.Errorf("%s, resumes %t: it says it resumed from %v", kind, resumes, got)
			}
			if !slices.ContainsFunc(k.lines, func(s string) bool { return strings.Contains(s, "didn't take the jump to 3:20") }) {
				t.Errorf("logged %q", k.lines)
			}
			k.do("stop", nil)
			if at := k.positions.Saved(a); resumes && at != 200 || !resumes && at == 200 {
				t.Errorf("%s, resumes %t: it goes on from %v", kind, resumes, at)
			}
		}
	}
}

// A TV that takes such a jump goes on from there: status counts on with it at once, as after any jump
// (#645), and doesn't stand at the place for as long as a TV may still say its old one.
func TestStatusGoesOnFromAHeldJumpTheTVTakes(t *testing.T) {
	for _, kind := range []string{"dlna", "lg"} {
		for _, resumes := range []bool{false, true} {
			k := newTable(t)
			k.finder.kind = func(string) string { return kind }
			a := k.film("a.mp4")
			if resumes {
				k.positions.Remember(a, 200, 600)
			}
			k.do("play", on("192.0.2.1"), a)
			k.settle()
			if !resumes {
				k.do("seek", nil, "200")
			}
			tv := k.begun(0)
			var read []int
			for i := range 8 {
				got, _ := k.Status().State.Get("position").(int)
				if read = append(read, got); got < 200+i-1 || got > 200+i {
					t.Errorf("%s, resumes %t: %d s after the jump to 200, status says %v", kind, resumes, i, read)
				}
				tv.at = float64(200 + i + 1)
				k.after(time.Second)
			}
			k.told(tv, "load", "seek 200")
		}
	}
}

// What it says stays until the next command, whatever the TV's own remote does; a pause that waited as
// well isn't one.
func TestHowLongARefusedHeldJumpIsSaid(t *testing.T) {
	start := func(t *testing.T, more ...string) (*table, *stage) {
		k := newTable(t)
		k.do("play", on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
		k.settle()
		k.do("seek", nil, "200")
		for _, cmd := range more {
			k.do(cmd, nil)
		}
		return k, k.begun(3)
	}
	t.Run("the TV's own remote", func(t *testing.T) {
		k, tv := start(t)
		k.after(graceLoad)
		tv.say = looked{state: "PAUSED_PLAYBACK"}
		k.after(time.Second)
		k.is("paused", heldRefused)
		tv.say = looked{state: "PLAYING"}
		k.after(time.Second)
		k.is("playing", heldRefused)
	})
	t.Run("a pause that waited too", func(t *testing.T) {
		k, _ := start(t, "pause")
		k.is("paused", heldRefused)
		k.do("resume", nil)
		k.is("playing", "")
	})
	t.Run("a pause", func(t *testing.T) {
		k, _ := start(t)
		k.do("pause", nil)
		k.is("paused", "")
	})
	t.Run("a jump", func(t *testing.T) {
		k, _ := start(t)
		k.do("seek", nil, "100")
		k.is("playing", "")
	})
	t.Run("another video", func(t *testing.T) {
		k, _ := start(t)
		k.do("next", nil)
		k.settle()
		k.is("starting", "Starting on the TV…")
	})
	t.Run("the end", func(t *testing.T) {
		k, tv := start(t)
		tv.at = 599
		k.after(graceLoad)
		tv.say = looked{state: "STOPPED"}
		for range 5 {
			k.after(time.Second)
		}
		if k.message == heldRefused {
			t.Error("it's still said:", k.state)
		}
	})
}

// The place to resume from stays until the video has come past it, or somebody jumps elsewhere.
func TestThePlaceToResumeFromStaysWhenItsRefused(t *testing.T) {
	for _, jumps := range []bool{false, true} {
		k := newTable(t)
		a := k.film("a.mp4")
		k.positions.Remember(a, 200, 600)
		k.do("play", on("192.0.2.1"), a)
		tv := k.begun(3)
		tv.at = 150
		k.after(saveEvery + time.Second)
		if at := k.positions.Saved(a); at != 200 {
			t.Fatal("before it's there it's", at)
		}
		want := 230
		if jumps {
			want = 100
			k.do("seek", nil, "100")
		}
		tv.at = float64(want)
		for range 3 {
			k.after(saveEvery + time.Second)
		}
		if at := k.positions.Saved(a); at != want {
			t.Errorf("jumps %t: then it's %v, not %d", jumps, at, want)
		}
	}
}

// In a broadcast the same is said of the TV that refused, and the others are where they were taken.
func TestABroadcastsHeldJumpATVRefuses(t *testing.T) {
	for _, kinds := range [][]string{{"a sony", "b sony"}, {"a lg", "b lg"}} {
		w, to := newWall(t, kinds...)
		a := w.film("a.mp4")
		w.positions.Remember(a, 200, 600)
		w.tvs["b"].noSeeks = true
		w.do("play", to, a)
		w.states("a playing", "b playing")
		if at := []int{w.place("a"), w.place("b")}; at[0] != 200 || at[1] > 1 {
			t.Error(kinds, "they're at", at)
		}
		if a, b := w.row("a").Get("message"), w.row("b").Get("message"); a != "" || b != heldRefused {
			t.Errorf("%v: a says %q, b %q", kinds, a, b)
		}
		w.put(func() {
			if !slices.ContainsFunc(w.log, func(s string) bool { return strings.Contains(s, "b didn't take the jump to 3:20") }) {
				t.Errorf("logged %q", w.log)
			}
		})
		w.goesTo(201, "a")
		w.goesTo(2, "b")
		w.lookedAt("a", "b")
		if at := w.place("b"); at > 3 {
			t.Error(kinds, "b is at", at)
		}
		w.put(func() { w.tvs["b"].say.state = "PAUSED_PLAYBACK" }) // its own remote
		w.pass(graceLoad + time.Second)
		w.states("a playing", "b paused")
		if b := w.row("b").Get("message"); b != heldRefused {
			t.Errorf("%v: paused, b says %q", kinds, b)
		}
		w.do("pause", nil)
		w.states("a paused", "b paused")
		if b := w.row("b").Get("message"); b != "" {
			t.Errorf("%v: after a command, b says %q", kinds, b)
		}
		w.do("stop", nil)
	}
}

// When the TV that the others go by refused it, the place to resume from stays.
func TestABroadcastsPlaceToResumeFromStaysWhenItsRefused(t *testing.T) {
	w, to := newWall(t, "a sony", "b sony")
	a := w.film("a.mp4")
	w.positions.Remember(a, 200, 600)
	w.tvs["a"].noSeeks, w.tvs["b"].noSeeks = true, true
	w.do("play", to, a)
	w.states("a playing", "b playing")
	w.goesTo(5, "a", "b")
	w.lookedAt("a", "b")
	if got := w.Status().State.Get("resumed_from"); got != 0 {
		t.Error("it says it resumed from", got)
	}
	w.do("stop", nil)
	if at := w.positions.Saved(a); at != 200 {
		t.Error("it goes on from", at)
	}
}

// And in a broadcast status goes on with a TV that took it.
func TestStatusGoesOnFromABroadcastsHeldJump(t *testing.T) {
	for _, kinds := range [][]string{{"a sony", "b sony"}, {"a lg", "b lg"}} {
		w, to := newWall(t, kinds...)
		a := w.film("a.mp4")
		w.positions.Remember(a, 200, 600)
		w.do("play", to, a)
		w.states("a playing", "b playing")
		read := []int{w.place("a")}
		for i := range 6 { // no looks between: as clients read it while the TV is slow to answer
			w.pass(time.Second)
			if read = append(read, w.place("a")); read[i+1] < 200+i || read[i+1] > 200+i+1 {
				t.Errorf("%v: %d s after the jump to 200, status says %v", kinds, i+1, read)
			}
		}
	}
}
