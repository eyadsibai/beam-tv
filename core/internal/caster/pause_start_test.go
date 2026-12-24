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

// lastSecond has the first of these play to its last second, on a DLNA TV or a Cast device.
func lastSecond(t *testing.T, via string, films ...string) (*table, *stage) {
	t.Helper()
	k := newTable(t)
	to := on("192.0.2.1")
	if via == "chromecast" {
		to = cast(to)
	}
	var paths []string
	for _, f := range films {
		paths = append(paths, k.film(f))
	}
	tv := k.plays(to, paths...)
	k.toLastSecond(tv)
	return k, tv
}

func (k *table) toLastSecond(tv *stage) {
	k.t.Helper()
	for tv.length, tv.at = 600, 595; tv.at < 599; {
		tv.at++
		k.after(time.Second)
	}
	k.statusAt("in its last second", "playing", 599)
}

// ends has the TV say that its video is over, for as long as it takes to be believed, and does what
// comes of that.
func (k *table) ends(tv *stage) {
	k.t.Helper()
	tv.say = looked{state: "STOPPED", why: "FINISHED"}
	k.after(graceSeek + time.Second)
	for range looksIdle {
		k.after(time.Second)
	}
	k.settle()
}

// A video that was over by the time it was paused is over: the next one waits, as whoever paused it
// expects no more to play. A TV that says by itself that it's paused, as some may at a video's end,
// or was paused by its own remote, asks for no such thing: Rimokon can't tell those two apart (#787).
func TestAPauseInTheLastSecondStopsTheQueue(t *testing.T) {
	says := func(state string) func(k *table, tv *stage) {
		return func(k *table, tv *stage) {
			tv.say = looked{state: state}
			k.after(graceSeek + time.Second)
			k.after(time.Second)
		}
	}
	does := func(cmd string) func(k *table, tv *stage) {
		return func(k *table, _ *stage) { k.do(cmd, nil) }
	}
	paused, plays := says("PAUSED_PLAYBACK"), says("PLAYING")
	for _, c := range []struct {
		name  string
		does  []func(k *table, tv *stage)
		waits bool
	}{
		{"paused", []func(*table, *stage){does("pause")}, true},
		{"paused with toggle", []func(*table, *stage){does("toggle")}, true},
		{"paused, and the TV was, for a while", []func(*table, *stage){does("pause"), paused, paused}, true},
		{"paused by the TV, then here", []func(*table, *stage){paused, does("pause")}, true},
		{"paused, resumed, and paused again", []func(*table, *stage){does("pause"), does("resume"), does("pause")}, true},
		{"not paused", nil, false},
		{"paused by the TV alone", []func(*table, *stage){paused}, false},
		{"paused, and resumed", []func(*table, *stage){does("pause"), does("resume")}, false},
		{"paused, and the TV's own remote had it go on", []func(*table, *stage){does("pause"), paused, plays}, false},
		{"that, then paused by the TV", []func(*table, *stage){does("pause"), paused, plays, paused}, false},
	} {
		for _, via := range []string{"dlna", "chromecast"} {
			t.Run(c.name+", "+via, func(t *testing.T) {
				k, tv := lastSecond(t, via, "a.mp4", "b.mp4")
				for _, do := range c.does {
					do(k, tv)
				}
				tv.told = nil
				k.ends(tv)
				want := map[bool]string{true: "paused", false: "starting"}[c.waits]
				if k.state != want || k.index != 1 || k.asked.waits != c.waits {
					t.Fatalf("then it's %s at %d, waiting %t; want %s at 1", k.state, k.index, k.asked.waits, want)
				}
				if !c.waits {
					return
				}
				if slices.Contains(tv.told, "load") {
					t.Errorf("the TV was told %q", tv.told)
				}
				k.do("resume", nil) // and that pause isn't of the next one
				k.settle()
				k.begins(tv)
				k.toLastSecond(tv)
				k.ends(tv)
				k.is("idle", "Finished")
			})
		}
	}
	k, tv := lastSecond(t, "dlna", "a.mp4") // the last one: it's over, as ever
	k.do("pause", nil)
	k.ends(tv)
	k.is("idle", "Finished")
}

// The pause was of the video that was on: another that's played since is played to its end.
func TestAPauseIsOfItsOwnVideo(t *testing.T) {
	for _, cmd := range [][]string{{"next"}, {"jump", "2"}} {
		k, tv := lastSecond(t, "dlna", "a.mp4", "b.mp4", "c.mp4")
		k.do("pause", nil)
		k.do(cmd[0], nil, cmd[1:]...)
		k.settle()
		k.begins(tv)
		k.toLastSecond(tv)
		k.ends(tv)
		if k.state != "starting" || k.index != 2 {
			t.Errorf("%s: it's %s at %d, want starting at 2", cmd[0], k.state, k.index)
		}
	}
}
