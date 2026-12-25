package discover

import (
	"net/netip"
	"testing"
)

func TestAudioControlAndRendererAdvertisementsAreDistinct(t *testing.T) {
	// Legacy speakers can still advertise rendering independently. A
	// control-only receiver must not inherit that flag from the description.
	for _, kind := range []string{"heos", "denon-avr", "sonos", "musiccast"} {
		for _, plays := range []bool{false, true} {
			d := deviceOf(netip.MustParseAddr("127.0.0.1"), kind, description{plays: plays}, &Cast{Video: true})
			if want := plays && kind != "denon-avr"; d.CanCast != want || d.Cast != "" {
				t.Errorf("%s with renderer=%t: cast=%t, want %t, separate display=%q", kind, plays, d.CanCast, want, d.Cast)
			}
		}
	}
}
