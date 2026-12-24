package caster

import (
	"context"
	"slices"
	"testing"
	"time"
)

// How one TV's part in a broadcast ends as it starts, or as it plays, by what the TV says.
func TestHowAMemberEnds(t *testing.T) {
	const ip = "192.0.2.1"
	for _, c := range []struct {
		name          string
		via, mode     string
		state         string // of the member before
		looks         int    // a second apart
		says          looked
		fetched       bool
		after         time.Duration // since the load, as it's looked at first
		want, message string
		told          []string
		before        string // its state a look before that
	}{
		{name: "a short video, over between two looks", via: "chromecast", mode: "direct", state: "starting", looks: 1,
			says: looked{state: "STOPPED", why: "FINISHED"}, after: graceLoad + time.Second, want: "finished"},
		{name: "the same, but its grace isn't over", via: "chromecast", mode: "direct", state: "starting", looks: 1,
			says: looked{state: "STOPPED", why: "FINISHED"}, after: time.Second, want: "starting", message: "Starting on the TV…"},
		{name: "a video in the device's own app", via: "chromecast", mode: "app", state: "starting", looks: 1,
			says: looked{state: "STOPPED", why: "FINISHED"}, after: graceLoad + time.Second, want: "starting", message: "Starting on the TV…"},
		{name: "one that fetched it, and played nothing", via: "dlna", mode: "stream", state: "starting", looks: 1, fetched: true,
			says: looked{state: "TRANSITIONING"}, after: startWait + time.Second, want: "error",
			message: "The TV fetched the start of the video but didn't play it", told: []string{"stop"}},
		{name: "one that fetched nothing", via: "dlna", mode: "stream", state: "starting", looks: 1,
			says: looked{state: "TRANSITIONING"}, after: startWait + time.Second, want: "error",
			message: "The TV didn't start playing. If it never fetched the video, run: rimokon firewall", told: []string{"stop"}},
		{name: "its YouTube app, which fetches it from the internet", via: "chromecast", mode: "app", state: "starting", looks: 1,
			says: looked{state: "TRANSITIONING"}, after: startWait + time.Second, want: "error",
			message: "The TV didn't start playing", told: []string{"stop"}},
		{name: "a Cast device that fails as it plays", via: "chromecast", mode: "direct", state: "playing", looks: looksIdle,
			says: looked{state: "STOPPED", why: "ERROR"}, after: graceLoad + time.Second, want: "error",
			message: "The Cast device stopped playing the video", before: "playing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			now := time.Unix(1_800_000_000, 0)
			sent := &Sent{}
			screen := &stage{}
			g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), server: &Server{}, changed: func() {}, log: func(string, string) {},
				formats: map[bool]*format{false: {sent: sent}, true: {sent: sent}}}
			m := &member{g: g, name: "a", tv: tv{screen: screen}, via: c.via, device: memberDevice{ips: []string{ip}}}
			g.members = []*member{m}
			m.starting()
			m.on.mode, m.on.length = c.mode, 600
			if c.state == "playing" {
				m.set("playing", "")
			}
			now = now.Add(c.after)
			if c.fetched { // less than a TV that plays it takes
				sent.fetches = map[string]*Fetch{ip: {Bytes: 1000, First: now, Last: now}}
			}
			screen.say = c.says
			for look := range c.looks {
				if look > 0 && m.state != c.before {
					t.Errorf("after %d looks it's %s, want %s", look, m.state, c.before)
				}
				m.look()
				now = now.Add(time.Second)
			}
			if m.state != c.want || m.message != c.message {
				t.Errorf("it's %s (%s), want %s (%s)", m.state, m.message, c.want, c.message)
			}
			if !slices.Equal(screen.told, c.told) {
				t.Errorf("the TV was told %q, want %q", screen.told, c.told)
			}
		})
	}
}

// A TV that starts further in is asked for the jump up to three times, as it may not take one yet. One
// that takes none of them plays from its start (#782).
func TestAMemberStartsFurtherIn(t *testing.T) {
	for refusals, want := range []int{1, 2, 3, 3} {
		now := time.Unix(1_800_000_000, 0)
		screen := &stage{say: looked{state: "PLAYING"}, noSeeks: refusals}
		g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), server: &Server{}, changed: func() {}, log: func(string, string) {},
			formats: map[bool]*format{false: {}}}
		m := &member{g: g, name: "a", tv: tv{screen: screen}, via: "dlna", on: memberOn{mode: "direct", length: 600}}
		g.members = []*member{m}
		m.starting()
		m.pos.at, m.asked.pending = 200, 200
		m.look()
		at := 200.0
		if refusals == 3 {
			at = 0
		}
		if m.state != "playing" || m.pos.at != at || m.asked.pending != 0 || !m.asked.owes {
			t.Errorf("refused %d times: %s at %g, to start at %g, owes %v", refusals, m.state, m.pos.at, m.asked.pending, m.asked.owes)
		}
		if told := slices.Repeat([]string{"seek 200"}, want); !slices.Equal(screen.told, told) {
			t.Errorf("refused %d times: the TV was told %q, want %q", refusals, screen.told, told)
		}
	}
}

// A file's length is what the TV says; and an LG that was taken back isn't seen to run on from there,
// so as it says it's loading, its clock standing, it isn't counted on (#664).
func TestAMemberGoesByWhatTheTVSays(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	screen := &stage{say: looked{state: "PLAYING"}, length: 600}
	g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {}}
	m := &member{g: g, tv: tv{screen: screen}, kind: "lg", via: "dlna", state: "playing", on: memberOn{mode: "direct"}, pos: memberPosition{seen: now}}
	looks := func(state string, at float64) float64 {
		now = now.Add(time.Second)
		screen.say.state, screen.at = state, at
		m.look()
		return m.shown()
	}
	looks("PLAYING", 10)
	looks("PLAYING", 11)
	if m.on.length != 600 {
		t.Errorf("it's %g s long, the TV says 600", m.on.length)
	}
	looks("PLAYING", 3)
	if got := looks("LG_TRANSITIONING", 3); got != 3 {
		t.Errorf("taken back to 0:03, and loading there: at %g", got)
	}
}
