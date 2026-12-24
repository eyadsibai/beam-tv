package discover

import (
	"fmt"
	"net/netip"
	"testing"
)

// What a device that was found is said to be, by its kind: named in its description or not, one
// that plays files or not, with a Cast screen or not.
func TestWhatADeviceOfEachKindIs(t *testing.T) {
	cast := &Cast{ID: "id", Name: "Cast name", Model: "Cast model", Video: true}
	for kind, want := range map[string][3]string{
		"lg":         {"LG webOS TV/LG control cast", "Den/ control cast", "Cast name/ control cast"},
		"samsung":    {"/ control cast", "Den/ control cast", "Cast name/ control cast"},
		"androidtv":  {"Android/Google TV/ control", "Den/ control cast", "Cast name/ control cast by id"},
		"chromecast": {"/", "Den/ cast", "Cast name/Google cast by id"},
		"dlna":       {"/", "Den/ cast", "Cast name/"},
		"toaster":    {"/", "Den/ cast", "Cast name/"},
	} {
		for i, c := range []struct {
			d    description
			cast *Cast
		}{{}, {d: description{name: "Den", plays: true}}, {cast: cast}} {
			is := deviceOf(netip.MustParseAddr("192.0.2.9"), kind, c.d, c.cast)
			got := fmt.Sprintf("%s/%s", is.Name, is.Maker)
			if is.CanControl {
				got += " control"
			}
			if is.CanCast {
				got += " cast"
			}
			if is.Cast != "" {
				got += " by " + is.Cast
			}
			if got != want[i] {
				t.Errorf("%s %d: %q, want %q", kind, i, got, want[i])
			}
		}
	}
	first := func(kind string) int { return order[kind] }
	for _, c := range [][2]string{{"lg", "chromecast"}, {"samsung", "dlna"}, {"androidtv", "dlna"}, {"chromecast", "sonos"}, {"dlna", "musiccast"}, {"dlna", "heos"}} {
		if first(c[0]) >= first(c[1]) {
			t.Errorf("%s isn't listed before %s", c[0], c[1])
		}
	}
}
