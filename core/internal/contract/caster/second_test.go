//go:build linux || darwin

package caster

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// Paused, cast status goes to the TV's second as soon as the TV says it's paused, if that's one
// ahead of where it was, and then stands. A DLNA TV says where it is in whole seconds, and isn't
// believed for 4 s after a pause: status went on by a second then, on two pauses of three on a real
// LG (#666). Paused as the TV's second has just changed, before the caster has seen it: the caster's
// own tests have the other moments, as this package has little time to spare in CI.
func TestAPausedStatusStands(t *testing.T) {
	f := newFixture(t)
	f.ok("play", f.video("a.mp4", nil, nil))
	f.untilFor(45*time.Second, object{"state": "playing", "position": func(v any) bool { return num(v) >= 9 }})
	f.tv.GoesOnLate(500 * time.Millisecond) // its second changes between the caster's looks, not just before one
	shifted := f.tv.State().PlayerState
	advanceReads := -1
	f.Within(10*time.Second, "the caster to observe the shifted TV clock", func() bool {
		after := f.tv.State().PlayerState
		if advanceReads < 0 && after.State == "PLAYING" && after.Position > shifted.Position {
			advanceReads = count(after.Actions, "GetPositionInfo")
		}
		return pauseClockShiftObserved(shifted, after, advanceReads)
	})
	was := num(f.status()["position"])
	for second := f.tv.State().Position; f.tv.State().Position == second; {
		time.Sleep(5 * time.Millisecond)
	}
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
		t.Errorf("from %v, the TV at %d: paused at %v, then at %s", was, tv, paused, strings.Join(read, ", "))
	}
}

// A fixed settling sleep assumes that the caster has observed the shifted
// renderer clock. The readiness predicate must establish both actual
// progress and fresh position reads before starting the pause check.
func TestPauseClockShiftObservation(t *testing.T) {
	t.Parallel()
	before := simkit.PlayerState{State: "PLAYING", Position: 9, Actions: []string{"GetPositionInfo", "GetTransportInfo"}}
	for _, tc := range []struct {
		name         string
		state        string
		position     int
		actions      []string
		advanceReads int
		ready        bool
	}{
		{"old observations", "PLAYING", 10, []string{"GetPositionInfo", "GetTransportInfo"}, 1, false},
		{"one fresh read", "PLAYING", 10, []string{"GetPositionInfo", "GetTransportInfo", "GetPositionInfo"}, 1, false},
		{"clock not advanced", "PLAYING", 9, []string{"GetPositionInfo", "GetPositionInfo", "GetTransportInfo", "GetPositionInfo"}, -1, false},
		{"paused renderer", "PAUSED_PLAYBACK", 10, []string{"GetPositionInfo", "GetPositionInfo", "GetPositionInfo"}, 2, false},
		{"reads before clock advance only", "PLAYING", 10, []string{"GetPositionInfo", "GetTransportInfo", "GetPositionInfo", "GetPositionInfo"}, 3, false},
		{"fresh observations and advanced clock", "PLAYING", 10, []string{"GetPositionInfo", "GetTransportInfo", "GetPositionInfo", "GetPositionInfo"}, 2, true},
	} {
		after := simkit.PlayerState{State: tc.state, Position: tc.position, Actions: tc.actions}
		if got := pauseClockShiftObserved(before, after, tc.advanceReads); got != tc.ready {
			t.Errorf("%s: ready=%t, want %t", tc.name, got, tc.ready)
		}
	}
}

func pauseClockShiftObserved(before, after simkit.PlayerState, advanceReads int) bool {
	reads := count(after.Actions, "GetPositionInfo")
	return after.State == "PLAYING" && after.Position > before.Position && advanceReads >= 0 &&
		reads > advanceReads && reads-count(before.Actions, "GetPositionInfo") >= 2
}
