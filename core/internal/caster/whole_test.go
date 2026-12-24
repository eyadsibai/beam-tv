package caster

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// converted is a TV with a conversion that was taken 30 s on from the middle of a second.
type converted struct {
	pass  func(time.Duration)
	look  func(state string, at float64)
	do    func(string)
	shows func() float64
	sure  func() float64
	start func() (offset float64, made []float64) // what the TV's clock counts from; where the video and its subtitles start
}

func convertedInTheQueue(t *testing.T, kind string) converted {
	k := newTable(t)
	k.finder.kind = func(string) string { return kind }
	k.do("play", on("192.0.2.1"), k.film("old.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	look := func(state string, at float64) {
		tv.say.state, tv.at, tv.unknown = state, at, false
		k.after(0)
	}
	look("TRANSITIONING", 0)
	k.clock = k.clock.Add(time.Second)
	look("PLAYING", 0)
	k.clock = k.clock.Add(graceLoad)
	for at := 98.0; at <= 100; at++ {
		k.clock = k.clock.Add(time.Second)
		look("PLAYING", at)
	}
	k.clock = k.clock.Add(700 * time.Millisecond)
	k.attempt.video.subs = "old.srt"
	k.do("seek", nil, "+30")
	return converted{pass: func(d time.Duration) { k.clock = k.clock.Add(d) }, look: look, do: func(cmd string) { k.do(cmd, nil) },
		shows: func() float64 { return float64(k.shows()) }, sure: k.sure,
		start: func() (float64, []float64) { return k.on.offset, starts(t, tv.last) }}
}

func convertedInABroadcast(t *testing.T, kind string) converted {
	now := time.Unix(1_800_000_000, 0)
	screen := &stage{length: 7200}
	g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {}, server: &Server{}, log: func(string, string) {},
		formats: map[bool]*format{false: {video: &prepared{length: 7200, convert: &Conversion{}, subs: "old.srt"}}}}
	m := &member{g: g, tv: tv{screen: screen, lg: kind == "lg"}, kind: kind, via: "dlna", state: "playing", on: memberOn{mode: "stream"}}
	g.members = []*member{m}
	g.seekTo(130.7, nil)
	if err := m.catchUp(); err != nil {
		t.Fatal(err)
	}
	return converted{pass: func(d time.Duration) { now = now.Add(d) },
		look: func(state string, at float64) { screen.say.state, screen.at = state, at; m.look() },
		do: func(cmd string) {
			g.paused, g.pauses = cmd == "pause", g.pauses+1
			if err := m.catchUp(); err != nil {
				t.Fatal(err)
			}
		},
		shows: func() float64 { return math.Floor(m.shown()) }, sure: m.sure,
		start: func() (float64, []float64) {
			return m.on.offset, append(starts(t, screen.last), g.formats[false].sent.Shared.at)
		}}
}

// starts are where the video and the subtitles a TV was handed start, by their addresses.
func starts(t *testing.T, h handed) []float64 {
	t.Helper()
	var video, subs float64
	_, query, _ := strings.Cut(h.url, "?")
	in := h.subs[strings.LastIndex(h.subs, "/t")+2:]
	if _, err := fmt.Sscanf(query, "t=%g", &video); err != nil {
		t.Fatal(h.url, err)
	}
	if _, err := fmt.Sscanf(in, "%g/", &subs); err != nil {
		t.Fatal(h.subs, err)
	}
	return []float64{video, subs}
}

// A conversion taken 30 s on, from the middle of a second, starts on a whole one: for the TV's clock,
// the video and the subtitles alike. Paused and resumed time after time from there, after looks with
// no answer too, status never goes back, and what's kept is a second the TV said (#666).
func TestAConversionStartsOnAWholeSecond(t *testing.T) {
	for _, f := range []struct {
		name string
		at   func(*testing.T, string) converted
	}{{"queue", convertedInTheQueue}, {"broadcast", convertedInABroadcast}} {
		for _, kind := range []string{"lg", "dlna"} {
			for _, late := range []float64{0, 0.3, 0.8} {
				for _, mute := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s, %s, %g s late, no answers: %t", f.name, kind, late, mute), func(t *testing.T) {
						for tenths := range 20 {
							pausesFrom(t, f.at(t, kind), kind, late, mute, 0.05+float64(tenths%10)/10, float64(tenths)*0.13)
						}
					})
				}
			}
		}
	}
}

// pausesFrom pauses and resumes six times, looking each second from first, playing for more s more.
func pausesFrom(t *testing.T, f converted, kind string, late float64, mute bool, first, more float64) {
	t.Helper()
	const step = 0.05
	offset, made := f.start()
	for _, at := range made {
		if offset != 130 || at != offset {
			t.Errorf("the TV's clock counts from %g; the video, its subtitles and what's shared start at %v", offset, made)
		}
	}
	tv, x, next, last, muted := &stopper{lg: kind == "lg"}, 0.0, first, 0.0, false
	said := map[float64]bool{offset: true}
	pass := func(d float64) {
		t.Helper()
		for end := x + d; x < end; {
			x += step
			f.pass(50 * time.Millisecond)
			if x >= next {
				next++
				state, at := tv.says(x)
				if muted {
					state = "?"
				} else {
					said[offset+at] = true
				}
				f.look(state, at)
			}
			if got := f.shows(); got < last {
				t.Fatalf("looks from %.2f, %g s more: at %.2f back from %g to %g, the TV at %g", first, more, x, last, got, offset+tv.place(x))
			} else {
				last = got
			}
			if !said[f.sure()] {
				t.Fatalf("looks from %.2f, %g s more: at %.2f it keeps %g, which the TV never said", first, more, x, f.sure())
			}
		}
	}
	f.look("TRANSITIONING", 0)
	pass(10)
	for range 6 {
		if mute {
			muted = true
			pass(4.2)
			muted = false
		}
		tv.pause(x)
		f.do("pause")
		pass(2.3)
		tv.resume(x)
		f.do("resume")
		pass(6 + more)
	}
}
