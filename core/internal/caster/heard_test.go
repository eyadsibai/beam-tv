package caster

import (
	"testing"
	"time"
)

// In a load's grace a TV's clock is of the new video only as far on as that can have played since,
// and a second more, from where it started.
func TestNearTheStartOfAVideoJustLoaded(t *testing.T) {
	loaded := time.Unix(1_800_000_000, 0)
	var h heard
	h.loaded(loaded)
	for _, tc := range []struct {
		at, start float64
		after     time.Duration
		want      bool
	}{
		{0, 0, 0, true}, {1, 0, 0, true}, {1.1, 0, 0, false},
		{4, 0, 3 * time.Second, true}, {5, 0, 3 * time.Second, false},
		{304, 300, 3 * time.Second, true}, {305, 300, 3 * time.Second, false},
		{0, 300, 3 * time.Second, true},  // it hasn't gone there yet
		{4, -20, 3 * time.Second, true},  // (a conversion that starts further on than status was)
		{5, -20, 3 * time.Second, false}, // and no earlier than its start
	} {
		if got := h.nearStart(tc.at, tc.start, loaded.Add(tc.after)); got != tc.want {
			t.Errorf("at %g, %s after a load at %g: %t", tc.at, tc.after, tc.start, got)
		}
	}
}

// A clock that stood still is seen to move by a place that the TV has said, 2 s on or more.
func TestAClockRunsAfterAll(t *testing.T) {
	for _, tc := range []struct {
		r     reply
		stuck bool
	}{{reply{at: 102, known: true}, false}, {reply{at: 101, known: true}, true}, {reply{at: 102}, true}} {
		h := heard{stuck: true, clock: clockWatch{from: 100}}
		if h.runsAfterAll(tc.r); h.stuck != tc.stuck {
			t.Errorf("at %g, known %t: it stands still: %t, want %t", tc.r.at, tc.r.known, h.stuck, tc.stuck)
		}
	}
}

// A held status goes by the TV's clock again once that's less than a second behind, or ahead. Held
// from an LG's run-on, also once it's further back than the run-on can have gone ahead.
func TestAHoldEndsAsTheTVsClockComesToIt(t *testing.T) {
	for _, tc := range []struct {
		tv       float64
		any, mid bool
	}{{100, false, true}, {109, false, true}, {110, false, false}, {113.9, false, false}, {114, true, true}, {115, true, true}, {200, true, true}} {
		if stood, mid := holdEnds(115, tc.tv, false), holdEnds(115, tc.tv, true); stood != tc.any || mid != tc.mid {
			t.Errorf("held at 115, the TV at %g: %t, mid-run %t", tc.tv, stood, mid)
		}
	}
}
