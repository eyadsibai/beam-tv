package caster

import (
	"testing"
	"time"
)

// What a look, a seek or a load has to put back. A copy of the caster broken in each of these places
// passed all other tests (#613).

// each has it for the queue's player and for a TV in a broadcast, an LG at 500 s.
func each(t *testing.T, stream bool, test func(t *testing.T, f followed)) {
	for name, at := range map[string]func(*testing.T, bool) followed{"player": playerAt, "broadcast": memberAt} {
		t.Run(name, func(t *testing.T) { test(t, at(t, stream)) })
	}
}

func (f followed) acts(what string, times int) {
	for range times {
		f.act(what)
	}
}

// A stream's TV clock counts as standing still only after 5 s of saying PLAYING, look after look: a look
// with no answer, or one that finds it paused, starts that over.
func TestAStandingClockIsCountedFromTheLookBefore(t *testing.T) {
	for _, between := range []string{"no answer", "paused"} {
		each(t, true, func(t *testing.T, f followed) {
			f.acts("plays", 3)
			f.acts("stands", 3)
			f.acts(between, 1)
			f.acts("stands", 4)
			if _, _, stuck := f.counts(); stuck {
				t.Errorf("%s: 3 s after it, it goes by the stream", between)
			}
			f.acts("stands", 3)
			if _, _, stuck := f.counts(); !stuck {
				t.Errorf("%s: 6 s after it, it doesn't go by the stream", between)
			}
		})
	}
}

// Paused and at once resumed, an LG that then says it's loading isn't seen to run on: its clock's last
// move was before the pause.
func TestAResumeDoesntRunOnFromBeforeThePause(t *testing.T) {
	each(t, false, func(t *testing.T, f followed) {
		f.acts("plays", 3)
		f.do("pause", 0)
		f.do("resume", 0)
		f.pass(graceSeek - time.Second + time.Millisecond) // the next look is just past the grace, and in runOn of that move
		at := f.tv.at
		f.act("loads")
		if !f.settle() {
			t.Fatal("the grace isn't over")
		}
		if midRun, _, _ := f.counts(); midRun {
			t.Error("it runs on from its clock's last move, which was before the pause")
		}
		if status, _ := f.at(); status != at {
			t.Errorf("status at %g, the TV at %g", status, at)
		}
	})
}

// Nor does one that a look found stopped in between.
func TestALookThatFindsItStoppedEndsTheRunOn(t *testing.T) {
	f := playerAt(t, false)
	f.acts("plays", 3)
	f.tv.say.state = "STOPPED"
	f.look()
	at := f.tv.at
	f.act("loads")
	if status, _ := f.at(); status != at {
		t.Errorf("status at %g, the TV at %g", status, at)
	}
}

// A seek while an LG's clock stands at 0:00 after the load counts from where it took it, half a second
// late, as any other of its seeks: not on as the stand did.
func TestASeekEndsAStand(t *testing.T) {
	each(t, false, func(t *testing.T, f followed) {
		f.stand()
		f.do("seek", 100)
		f.pass(time.Second)
		if status, _ := f.at(); status != 100 && status != 100.5 { // (the player's is in whole seconds)
			t.Errorf("a second later status is at %g, want 100.5", status)
		}
	})
}

// Once a stream's TV clock runs again, where the TV is goes by that, however long ago the stream was
// last fetched.
func TestAClockThatRunsAgainIsTrustedWithoutTheStream(t *testing.T) {
	m, screen, now := playing("dlna")
	m.heard.clock.observe(500, *now)
	m.heard.stuck, m.pos.flow = true, flowClock{until: now.Add(flowGap)}
	*now = now.Add(time.Second)
	screen.at = 502
	m.look()
	*now = now.Add(time.Minute)
	m.g.members = []*member{m}
	if m.heard.stuck || m.g.leader() != m {
		t.Errorf("it's stuck: %t; nor does it lead, as where it is isn't trusted", m.heard.stuck)
	}
	if got := m.where(); got != 562 {
		t.Errorf("a minute later the others would be taken to %g, want 562", got)
	}
}

// Handed the video anew, an LG in a broadcast has nothing of before: not that its clock was seen to run,
// so while that stands at 0:00 its word isn't taken; nor what the stream bore out.
func TestALoadStartsOverInABroadcast(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		m, screen, now := playing("lg")
		looks := func(state string, at float64) {
			*now = now.Add(time.Second)
			screen.say.state, screen.at = state, at
			m.look()
		}
		looks("PLAYING", 501)
		looks("PLAYING", 502)
		m.pos.flow.until = now.Add(flowGap)
		m.g.from = 0
		m.on.length = 1 // of what it had
		if err := m.load(false); err != nil {
			t.Fatal(err)
		}
		if m.on.length != 7200 {
			t.Errorf("it's %g s long before the TV has said so, want 7200", m.on.length)
		}
		screen.say.state = "PLAYING"
		for m.state == "starting" {
			looks("PLAYING", 0)
		}
		if m.pos.stand.IsZero() {
			t.Fatal("status doesn't count on as its clock stands at 0:00")
		}
		screen.unknown = unknown
		from := m.shown()
		looks("TRANSITIONING", 0)
		if got := m.shown(); m.state != "playing" || got != from+1 {
			t.Errorf("a second on, loading, its clock at 0:00 (unknown %t): %s at %g, want %g", unknown, m.state, got, from+1)
		}
		*now = now.Add(flowGap)
		if !m.positionTrusted(*now) {
			t.Error("where it is isn't trusted, for the stream of before")
		}
	}
}

// One look that finds a TV stopped isn't the end of a video, whatever looks at the one before it, or at
// the same one before a jump, had found.
func TestTheLooksThatFoundItStoppedAreCountedAnew(t *testing.T) {
	once := func(k *table, tv *stage) { // (any other look at it as it plays would start the count over)
		k.t.Helper()
		tv.say = looked{state: "PLAYING"}
		k.after(time.Second)
		k.is("playing", "")
		tv.say = looked{state: "STOPPED"}
		k.after(graceLoad + time.Second)
		k.is("playing", "")
	}
	t.Run("the next video", func(t *testing.T) {
		k, tv := lastSecond(t, "dlna", "a.mp4", "b.mp4")
		k.ends(tv)
		if k.index != 1 {
			t.Fatal("it's at", k.index)
		}
		once(k, tv)
	})
	t.Run("a jump in a conversion", func(t *testing.T) {
		k := newTable(t)
		tv := k.plays(on("192.0.2.1"), k.film("old.mp4"))
		tv.say = looked{state: "STOPPED"}
		for range looksIdle - 1 {
			k.after(time.Second)
		}
		k.do("seek", nil, "100")
		once(k, tv)
	})
}

// Another video, right after a seek in the last one, is followed by its own clock from its start.
func TestAnotherVideoRightAfterASeek(t *testing.T) {
	k := newTable(t)
	tv := k.plays(on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
	k.do("seek", nil, "300")
	k.do("next", nil)
	k.settle()
	tv.say = looked{state: "PLAYING"}
	for at := 0.0; at <= 4; at++ {
		tv.at = at
		k.after(time.Second)
		k.statusAt("its clock runs", "playing", at)
	}
}

// A clock that stands is of the video before, though the time since the load comes to where it is.
func TestAStandingClockIsntTheNewVideos(t *testing.T) {
	k := newTable(t)
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.say, tv.at = looked{state: "PLAYING"}, 5
	for range graceLoad / time.Second {
		k.after(time.Second)
		k.statusAt("the TV's clock stands at 0:05", "playing", 0)
	}
}
