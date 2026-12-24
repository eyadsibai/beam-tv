package caster

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A pause from beam moves where status and other TVs go on from to where the video has played on to
// since the TV last said where it is. What's kept to resume from, and whether a TV that then stops
// had finished, still go by where it last said, however long ago that was (#715).

// In the queue: as an LG's clock stands at 0:00 after a load.
func TestAPauseInAStandKeepsTheTVsPlace(t *testing.T) {
	for _, tc := range []struct {
		name   string
		starts float64 // where the video handed over starts, of 600 s
	}{{"kept", 535}, {"not over", 565}, {"kept, paused twice", 535}, {"not over, paused twice", 565}} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTable(t)
			tv := standIn(t, k)
			k.on.offset = tc.starts
			for range 10 {
				k.after(time.Second)
			}
			k.do("pause", nil)
			if strings.HasSuffix(tc.name, "twice") {
				k.do("resume", nil)
				k.after(time.Second)
				k.do("pause", nil)
			}
			if got := number(k.Status().State.Get("position")); k.state != "paused" || got < tc.starts+7 {
				t.Fatalf("paused: %s at %g", k.state, got)
			}
			src := k.current().Src
			if strings.HasPrefix(tc.name, "kept") {
				k.do("stop", nil)
				if got := k.positions.Saved(src); got != 535 {
					t.Errorf("the TV was at 535: it would resume from %d", got)
				}
				return
			}
			tv.say = looked{state: "STOPPED"}
			k.after(graceSeek)
			for range looksIdle {
				k.after(time.Second)
			}
			k.is("stopped", "Stopped on the TV")
		})
	}
}

// In a broadcast: as an LG's clock stands, and as the leader plays on without saying where it is,
// after a seek or not. Others are still taken to where it has played on to.
func TestABroadcastPauseKeepsTheTVsPlace(t *testing.T) {
	for _, how := range []string{"a stand", "a stand, paused twice", "not saying where", "a seek, then not saying where"} {
		for _, tc := range []struct {
			name string
			from float64
		}{{"kept", 535}, {"not over", 565}} {
			t.Run(how+", "+tc.name, func(t *testing.T) {
				now := time.Unix(1_800_000_000, 0)
				screen := &stage{say: looked{state: "PLAYING"}, unknown: !strings.HasPrefix(how, "a stand")}
				g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {},
					formats: map[bool]*format{false: {}}, item: item{Src: "a.mp4"}, length: 600, seen: true,
					positions: &Positions{Path: filepath.Join(t.TempDir(), "positions.json")}, kept: func(err error) {
						if err != nil {
							t.Error(err)
						}
					}}
				m := &member{g: g, tv: tv{screen: screen}, kind: "lg", via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 600},
					pos: memberPosition{at: tc.from, seen: now}}
				played := 20.0
				switch how {
				case "a stand", "a stand, paused twice":
					m.on.offset, m.pos.stand, played = tc.from, now, 7
				case "a seek, then not saying where":
					m.pos.goesOn = now
				}
				g.members = []*member{m}
				look := func() { now = now.Add(time.Second); m.look() }
				for range int(played) {
					look()
				}
				pauses := []bool{true}
				if strings.HasSuffix(how, "twice") {
					pauses = []bool{true, false, true}
				}
				for _, g.paused = range pauses {
					g.pauses++
					if err := m.catchUp(); err != nil {
						t.Fatal(err)
					}
				}
				if got := m.where(); m.state != "paused" || got != tc.from+played {
					t.Fatalf("%s, others taken to %g, not %g", m.state, got, tc.from+played)
				}
				if tc.name == "kept" {
					g.savePosition()
					if got := g.positions.Saved("a.mp4"); got != 535 {
						t.Errorf("the TV was at 535: it would resume from %d", got)
					}
					return
				}
				screen.say = looked{state: "STOPPED"}
				now = now.Add(graceSeek)
				for range looksIdle {
					look()
				}
				if m.state != "stopped" {
					t.Errorf("the TV was at %g of 600: %s", tc.from, m.state)
				}
			})
		}
	}
}
