//go:build linux || darwin

package caster

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Paused, cast status stands where it was, within a second of the TV, though a DLNA TV says where
// it is in whole seconds and isn't believed for 4 s after a pause: it went on by a second then, on
// two pauses of three on a real LG (#666). Paused at a few moments of the TV's second.
func TestAPausedStatusStands(t *testing.T) {
	f := newFixture(t)
	f.ok("play", f.video("a.mp4", nil, nil))
	f.untilFor(45*time.Second, object{"state": "playing", "position": func(v any) bool { return num(v) >= 9 }})
	for i := range 5 {
		time.Sleep(time.Duration(i) * 300 * time.Millisecond)
		was := num(f.status()["position"])
		f.ok("pause")
		paused := num(f.status()["position"])
		var read []string
		moved := false
		for range 22 { // past the time a TV still says what it did before a pause
			time.Sleep(250 * time.Millisecond)
			st := f.status()
			read = append(read, fmt.Sprint(st["position"]))
			moved = moved || st["state"] != "paused" || num(st["position"]) != paused
		}
		if tv := f.tv.State().Position; moved || paused < was || paused < tv-1 || paused > tv+1 {
			t.Errorf("pause %d, at %v, the TV at %d: paused at %v, then at %s", i+1, was, tv, paused, strings.Join(read, ", "))
		}
		f.ok("resume")
		f.until(object{"state": "playing"})
		time.Sleep(6 * time.Second) // it goes by the TV's clock again, not by its own count since the resume
	}
}
