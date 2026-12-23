package caster

import (
	"slices"
	"testing"
	"time"
)

// A pause that comes before the video plays is kept, and made once it does; a resume before then
// takes it back (#684).

func TestAPauseBeforeItPlays(t *testing.T) {
	for _, tc := range []struct {
		name    string
		getting []string // while the video is got ready
		starts  []string // once the TV has it
		paused  bool
	}{
		{"getting ready", []string{"pause"}, nil, true},
		{"starting", nil, []string{"pause"}, true},
		{"twice", []string{"pause"}, []string{"pause"}, true},
		{"toggle", nil, []string{"toggle"}, true},
		{"resumed", nil, []string{"pause", "resume"}, false},
		{"resumed once the TV has it", []string{"pause"}, []string{"resume"}, false},
		{"toggled twice", []string{"toggle"}, []string{"toggle"}, false},
		{"only resumed", nil, []string{"resume"}, false},
	} {
		for _, kind := range []string{"lg", "dlna", "chromecast"} {
			t.Run(tc.name+", "+kind, func(t *testing.T) {
				k := newTable(t)
				k.finder.kind = func(string) string { return kind }
				to := on("192.0.2.1")
				if kind == "chromecast" {
					to = cast(to)
				}
				k.do("play", to, k.film("a.mp4"))
				for _, cmd := range tc.getting {
					k.do(cmd, nil)
					k.is("preparing", k.message)
				}
				k.settle()
				for _, cmd := range tc.starts {
					k.do(cmd, nil)
				}
				k.is("starting", "Starting on the TV…")
				tv := k.tvs["192.0.2.1"]
				k.told(tv, "load") // before it plays, a TV takes no pause
				tv.say, tv.length = looked{state: "PLAYING"}, 600
				for tries := 0; k.state == "starting" && tries < 5; tries++ { // an LG plays once its clock runs
					tv.at++
					k.after(time.Second)
				}
				state, told := "playing", []string(nil)
				if tc.paused {
					state, told = "paused", []string{"pause"}
				}
				k.is(state, "")
				for range 10 { // told once, and it stays so
					k.after(time.Second)
				}
				k.is(state, "")
				k.told(tv, told...)
				if tc.paused {
					k.do("resume", nil)
					k.is("playing", "")
				}
			})
		}
	}
}

// The jump to where it goes on from is made first, and that's where it stands.
func TestAPauseBeforeItPlaysFromWhereItWasStopped(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	k.positions.Remember(a, 300, 600)
	k.do("play", on("192.0.2.1"), a)
	k.settle()
	k.do("pause", nil)
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("paused", "")
	k.told(tv, "load", "seek 300", "pause")
	if got := number(k.Status().State.Get("position")); got != 300 {
		t.Errorf("paused at %g, not 300", got)
	}
	k.do("stop", nil)
	if got := k.positions.Saved(a); got != 300 {
		t.Errorf("it would resume from %d, not 300", got)
	}
}

// It's a pause of that video: another one, or the same started again, plays.
func TestAPauseBeforeItPlaysIsOfThatVideo(t *testing.T) {
	for _, cmds := range [][]string{{"next"}, {"stop", "resume"}, {"restart"}} {
		t.Run(cmds[0], func(t *testing.T) {
			k := newTable(t)
			k.do("play", on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
			k.settle()
			k.do("pause", nil)
			for _, cmd := range cmds {
				k.do(cmd, nil)
			}
			k.settle()
			tv := k.tvs["192.0.2.1"]
			tv.say = looked{state: "PLAYING"}
			k.after(time.Second)
			k.is("playing", "")
			if slices.Contains(tv.told, "pause") {
				t.Errorf("the TV was told %q", tv.told)
			}
		})
	}
}

// A conversion starts over for a jump: a pause meanwhile is made once it plays from there.
func TestAPauseAsAConversionJumps(t *testing.T) {
	k := newTable(t)
	tv := k.plays(on("192.0.2.1"), k.film("old.mp4"))
	k.do("seek", nil, "100")
	k.is("starting", "Jumping…")
	k.do("pause", nil)
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("paused", "")
	k.told(tv, "load", "pause")
	if got := number(k.Status().State.Get("position")); got != 100 {
		t.Errorf("paused at %g, not 100", got)
	}
}

// shortOne has the first of these be over on a Cast device before Beam saw it play, paused before that.
func shortOne(t *testing.T, films ...string) (*table, *stage) {
	t.Helper()
	k := newTable(t)
	var paths []string
	for _, f := range films {
		paths = append(paths, k.film(f))
	}
	k.do("play", cast(on("192.0.2.1")), paths...)
	k.settle()
	k.do("pause", nil)
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "STOPPED", why: "FINISHED"}
	k.after(graceLoad + time.Second)
	return k, tv
}

// A pause that comes too late for a very short video is for the next one: the queue stops there, and that
// one waits until it's played (#721).
func TestAPauseOfAVideoThatIsOverStopsTheQueue(t *testing.T) {
	k, tv := shortOne(t, "a.mp4", "b.mp4", "c.mp4")
	waits := func(when string, index int) {
		t.Helper()
		k.is("paused", "")
		st := k.Status().State
		if st.Get("index") != index || text(st.Get("title")) != text(k.items[index].Title) || st.Get("position") != 0 || st.Get("duration") != 0 {
			t.Errorf("%s: status says %v, %v, at %v of %v", when, st.Get("index"), st.Get("title"), st.Get("position"), st.Get("duration"))
		}
	}
	waits("once it's over", 1)
	for range 40 { // the TV has nothing, and isn't asked
		k.after(time.Second)
	}
	waits("later", 1)
	k.do("pause", nil)
	waits("paused again", 1)
	if err := k.Do("seek", []any{"30"}, nil); err == nil || err.Error() != "that video is waiting to start; resume it first" {
		t.Errorf("seek: %v", err)
	}
	waits("after a jump", 1)
	k.told(tv, "load")
	k.do("resume", nil)
	k.settle()
	k.is("starting", "Starting on the TV…")
	if k.index != 1 {
		t.Errorf("then it's at %d", k.index)
	}
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("playing", "")
	if slices.Contains(tv.told, "pause") {
		t.Errorf("the pause came again: %q", tv.told)
	}
}

// What else is done with a queue that waits.
func TestAQueueThatWaits(t *testing.T) {
	for _, c := range []struct {
		cmd   []string
		state string
		index int
		left  int
	}{
		{[]string{"toggle"}, "starting", 1, 3},
		{[]string{"next"}, "starting", 2, 3},
		{[]string{"prev"}, "starting", 0, 3},
		{[]string{"restart"}, "starting", 1, 3},
		{[]string{"jump", "3"}, "starting", 2, 3},
		{[]string{"stop"}, "stopped", 1, 3},
		{[]string{"clear"}, "idle", -1, 0},
		{[]string{"remove", "2"}, "paused", 1, 2}, // c waits now
		{[]string{"remove", "1"}, "paused", 0, 2},
		{[]string{"move", "2", "3"}, "paused", 2, 3},
	} {
		t.Run(c.cmd[0]+" "+c.cmd[len(c.cmd)-1], func(t *testing.T) {
			k, tv := shortOne(t, "a.mp4", "b.mp4", "c.mp4")
			tv.told = nil
			k.do(c.cmd[0], nil, c.cmd[1:]...)
			k.settle()
			if c.state == "paused" {
				k.after(time.Minute)
			}
			if k.state != c.state || k.index != c.index || len(k.items) != c.left {
				t.Errorf("it's %s at %d of %d, not %s at %d of %d", k.state, k.index, len(k.items), c.state, c.index, c.left)
			}
			if slices.Contains(tv.told, "stop") {
				t.Errorf("the TV, which plays nothing of ours, was told %q", tv.told)
			}
		})
	}
	k, _ := shortOne(t, "a.mp4", "b.mp4")
	k.do("remove", nil, "2")
	k.is("idle", "")
	k, _ = shortOne(t, "a.mp4") // the last one: it's over, as ever
	k.is("idle", "Finished")
}
