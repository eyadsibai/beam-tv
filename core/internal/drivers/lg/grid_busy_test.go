package lg

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// Grid typing on an app that's busy, or not where typing expects it.

// typeOnto types units on tv, at most for a minute: the message it stopped with, and what's left.
func typeOnto(t *testing.T, tv *fakePlex, app string, units ...unit) (msg string, left []unit) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	call, sock := onTV(t, tv, nil)
	msg, err := gridType(ctx, call, sock, app, &units, nil)
	if err != nil {
		t.Fatalf("typing: %v", err)
	}
	return msg, units
}

func (f *fakePlex) got() (typed string, keys []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.typed), slices.Clone(f.keys)
}

func letters(s string) []unit { return gridUnits([]op{{kind: "text", text: s}}) }

// The highlight is in the results beside the letters: it's brought back towards them, which is
// the other way for a right-to-left app.
func TestGridComesBackFromTheResults(t *testing.T) {
	for _, tc := range []struct{ app, back, text string }{
		{"cdp-30", "LEFT", "a"}, {"net.mbc.shahid-lgapp", "RIGHT", "ا"},
	} {
		tv := &fakePlex{g: layoutsOf(tc.app)[0].g, memo: -1, beside: tc.back}
		msg, left := typeOnto(t, tv, tc.app, letters(tc.text)...)
		typed, keys := tv.got()
		if msg != "" || len(left) != 0 || typed != tc.text || !slices.Equal(keys, []string{tc.back, "ENTER"}) {
			t.Errorf("%s: %q, left %v, typed %q with %v", tc.app, msg, left, typed, keys)
		}
	}
}

// What the keyboard has no key for is passed over, and the rest typed.
func TestGridPassesOverWhatItHasNoKeyFor(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1}
	msg, left := typeOnto(t, tv, "cdp-30", letters("a€b")...)
	if typed, keys := tv.got(); msg != "" || len(left) != 0 || typed != "ab" {
		t.Errorf("%q, left %v, typed %q with %v", msg, left, typed, keys)
	}
}

// Prime's Clear key, then a letter, each walked to from where the highlight is by then.
func TestGridClearsPrimeByItsOwnKey(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("amazon")[0].g, memo: -1, typed: []rune("old")}
	msg, left := typeOnto(t, tv, "amazon", append([]unit{{kind: "clear"}}, letters("z")...)...)
	typed, keys := tv.got()
	want := strings.Fields("DOWN DOWN DOWN DOWN DOWN RIGHT RIGHT RIGHT RIGHT DOWN DOWN DOWN ENTER UP UP UP UP LEFT LEFT LEFT ENTER")
	if msg != "" || len(left) != 0 || typed != "z" || !slices.Equal(keys, want) {
		t.Errorf("%q, left %v, typed %q with %v", msg, left, typed, keys)
	}
}

// Prime loses a step on the way to its Clear key: whatever is highlighted there isn't pressed.
// Backspace is, as often as a search is long, without waiting for each to show once the box
// is empty.
func TestGridDeletesWhenPrimesClearIsMissed(t *testing.T) {
	t.Parallel()
	g := layoutsOf("amazon")[0].g
	tv := &fakePlex{g: g, r: g.B, c: 4, memo: -1, typed: []rune("old"),
		drops: func(n int, _ string) bool { return n == 2 }}
	from := time.Now()
	msg, left := typeOnto(t, tv, "amazon", unit{kind: "clear"})
	if typed, keys := tv.got(); msg != "" || len(left) != 0 || typed != "" || tv.enters() != 30 {
		t.Errorf("%q, left %v, typed %q, %d OKs (keys %v)", msg, left, typed, tv.enters(), keys)
	}
	if took := time.Since(from); took > 30*time.Second {
		t.Errorf("it took %v", took)
	}
}

// An app that never moves the highlight: typing gives up after seven tries, with nothing pressed.
func TestGridGivesUpWhenTheHighlightWontMove(t *testing.T) {
	t.Parallel()
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1, drops: func(int, string) bool { return true }}
	msg, left := typeOnto(t, tv, "cdp-30", letters("b")...)
	_, keys := tv.got()
	if msg != "the highlight on Plex's letters keeps landing somewhere unexpected; try again" || !slices.Equal(left, letters("b")) {
		t.Errorf("%q, left %v", msg, left)
	}
	if !slices.Equal(keys, slices.Repeat([]string{"RIGHT"}, 7)) {
		t.Errorf("pressed %v", keys)
	}
}

// An app that loses a step on the way to every letter gets them all: each letter has its own tries.
func TestGridCountsTheTriesOfEachLetter(t *testing.T) {
	t.Parallel()
	arrows := 0
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1, drops: func(_ int, name string) bool {
		if name == "ENTER" {
			return false
		}
		arrows++
		return arrows%2 == 1
	}}
	msg, left := typeOnto(t, tv, "cdp-30", letters("babababab")...)
	if typed, keys := tv.got(); msg != "" || len(left) != 0 || typed != "babababab" {
		t.Errorf("%q, left %v, typed %q with %v", msg, left, typed, keys)
	}
}

// The same for the switch to the other alphabet, lost once for every letter.
func TestGridCountsTheSwitchesOfEachLetter(t *testing.T) {
	t.Parallel()
	shahid := layoutsOf("net.mbc.shahid-lgapp")
	en := layoutNamed(shahid, "en")
	var tv *fakePlex
	toggles := 0
	tv = &fakePlex{g: en, r: en.B, memo: -1, layouts: shahid, drops: func(_ int, name string) bool {
		if name != "ENTER" || tv.r != tv.g.B {
			return false
		}
		toggles++
		return toggles%2 == 1
	}}
	msg, left := typeOnto(t, tv, "net.mbc.shahid-lgapp", letters("اaاaا")...)
	if typed, keys := tv.got(); msg != "" || len(left) != 0 || typed != "اaاaا" {
		t.Errorf("%q, left %v, typed %q with %v", msg, left, typed, keys)
	}
}

// A step lost on a longer walk: it goes on from where the highlight got to, not from the start.
func TestGridWalksOnFromWhereItGotTo(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1, drops: func(n int, _ string) bool { return n == 2 }}
	msg, left := typeOnto(t, tv, "cdp-30", letters("z")...)
	typed, keys := tv.got()
	want := strings.Fields("DOWN DOWN DOWN DOWN RIGHT DOWN ENTER")
	if msg != "" || len(left) != 0 || typed != "z" || !slices.Equal(keys, want) {
		t.Errorf("%q, left %v, typed %q with %v", msg, left, typed, keys)
	}
}

// The search is left in the middle of a walk: nothing is pressed on what came instead.
func TestGridStopsWhenTheGridGoesAway(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1}
	tv.afterKey = func(string) {
		tv.mu.Lock()
		defer tv.mu.Unlock()
		tv.gone = true
	}
	msg, left := typeOnto(t, tv, "cdp-30", letters("b")...)
	if _, keys := tv.got(); msg != "open Plex's search first: its letter grid isn't on the screen" ||
		!slices.Equal(left, letters("b")) || !slices.Equal(keys, []string{"RIGHT"}) {
		t.Errorf("%q, left %v, pressed %v", msg, left, keys)
	}
}
