//go:build linux || darwin

package status

import (
	"slices"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// A timer that goes off for no TV there is, or with a key that isn't the timer's, turns nothing off.
func TestSleep_OnlyItsTVWithItsKey(t *testing.T) {
	h := newSleep(t)
	h.Beam("tv", "off", "--in", "1h").WantMatch(0, "living turns off(?s:.*)", "")
	_, args := h.unit()
	name, key := len(args)-2, len(args)-1
	if args[name] != "living" || args[name-1] != "fire" {
		t.Fatalf("the timer runs %q", args)
	}
	goesOff := func(at int, word string) {
		t.Helper()
		other := slices.Clone(args)
		other[at] = word
		h.startAsSystemd(other).Wait()
		if h.off() {
			t.Fatalf("a timer that runs %q turned the TV off", other[name-2:])
		}
	}
	for _, tv := range contract.NotTVs("living") {
		goesOff(name, tv)
	}
	for _, k := range append(contract.NotKeys(args[key]), "") {
		goesOff(key, k)
	}
	h.fire()
	if !h.off() {
		t.Error("the timer itself left the TV on")
	}
}
