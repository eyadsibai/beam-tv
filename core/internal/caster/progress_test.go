package caster

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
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
