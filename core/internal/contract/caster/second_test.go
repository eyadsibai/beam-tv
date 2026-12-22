//go:build linux || darwin

package caster

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Paused, cast status goes to the TV's second as soon as the TV says it's paused, if that's one
// ahead of where it was, and then stands. A DLNA TV says where it is in whole seconds, and isn't
// believed for 4 s after a pause: status went on by a second then, on two pauses of three on a real
// LG (#666). Paused as the TV's second has just changed, before the caster has seen it,
// and in the middle of one: the caster's own tests have the other moments.
func TestAPausedStatusStands(t *testing.T) {
	f := newFixture(t)
	f.ok("play", f.video("a.mp4", nil, nil))
	f.untilFor(45*time.Second, object{"state": "playing", "position": func(v any) bool { return num(v) >= 9 }})
	f.tv.GoesOnLate(500 * time.Millisecond) // its second changes between the caster's looks, not just before one
	time.Sleep(3 * time.Second)
	for i, into := range []time.Duration{0, 500 * time.Millisecond} {
		if i > 0 {
			f.ok("resume")
			f.until(object{"state": "playing"})
			time.Sleep(6 * time.Second) // it goes by the TV's clock again, not by its own count since the resume
		}
		was := num(f.status()["position"])
		for second := f.tv.State().Position; f.tv.State().Position == second; {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(into)
		f.ok("pause")
		paused := num(f.status()["position"])
		var read []string
		moved, wrong := false, false
		for quarter := range 22 { // past the time a TV still says what it did before a pause
			time.Sleep(250 * time.Millisecond)
			st := f.status()
			read = append(read, fmt.Sprint(st["position"]))
			at := num(st["position"])
			if quarter < 8 && at == paused+1 && !moved { // the TV has said so: once, within 2 s
				moved, paused = true, at
			}
			wrong = wrong || st["state"] != "paused" || at != paused
		}
		if tv := f.tv.State().Position; wrong || paused < was || paused < tv || paused > tv+1 {
			t.Errorf("pause %d, at %v, the TV at %d: paused at %v, then at %s", i+1, was, tv, paused, strings.Join(read, ", "))
		}
	}
}
