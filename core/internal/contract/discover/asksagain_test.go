//go:build linux || darwin

package discover

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// A request lost, or an answer that comes late (#186). What they ask of a search:
//
//   - every search and the mDNS question go out at least twice, by multicast and to each
//     address, the second more than deaf after the first and within a second of it;
//   - it reads the answers from its first request on, while it still sends;
//   - it goes on listening for at least 3 s after its first request, and 1.7 s after its last.
//
// What the lab can't show is internal/shared/discover's own tests' (the package's comment).

// deaf is how long after the first request of a kind a device hears no more of it.
const deaf = 150 * ms

func deafTo(way string) func(*contract.Device) {
	return func(d *contract.Device) {
		d.Deaf = deaf
		d.NoMulticast, d.NoUnicast = way == "multicast", way == "unicast"
	}
}

func TestAsksAgain_EveryRequestIsSentAgain(t *testing.T) {
	h := newHome(t, goDoes)
	_, heard := h.discover(bravia, chromecast)
	for _, how := range []string{"multicast", "unicast"} {
		for _, st := range []string{renderer, webos, samsung, heos} {
			n := 0
			for _, s := range heard["192.0.2.9"].SSDP {
				if s.How == how && s.ST == st {
					n++
				}
			}
			if n != 3 {
				t.Errorf("%s %s: sent %d times, want 3", how, st, n)
			}
		}
		n := 0
		for _, q := range heard["192.0.2.14"].MDNS {
			if q.How == how {
				n++
			}
		}
		if n != 3 {
			t.Errorf("%s mDNS: sent %d times, want 3", how, n)
		}
	}
}

func TestAsksAgain_TheFirstOfEachRequestLost(t *testing.T) {
	h := newHome(t, goDoes)
	got, heard := h.discover(with(bravia, deafTo("")), with(chromecast, deafTo("")))
	want(t, got, both())
	if !hows(heard["192.0.2.9"].SSDP)["lost multicast"] { // the first was lost
		t.Errorf("192.0.2.9 lost none: %+v", heard["192.0.2.9"].SSDP)
	}
	lost := false
	for _, q := range heard["192.0.2.14"].MDNS {
		lost = lost || q.How == "lost multicast"
	}
	if !lost {
		t.Errorf("192.0.2.14 lost none: %+v", heard["192.0.2.14"].MDNS)
	}
}

func TestAsksAgain_TheFirstLostByADeviceThatHearsOneWayOnly(t *testing.T) {
	h := newHome(t, goDoes)
	// Behind a firewall on this computer, only what's sent to a device's own address is answered
	for _, way := range []string{"unicast", "multicast"} {
		got, _ := h.discover(with(bravia, deafTo(way)), with(chromecast, deafTo(way)))
		want(t, got, both())
	}
}

func TestAsksAgain_TheFirstLostAndTheNextAnsweredLate(t *testing.T) {
	h := newHome(t, goDoes)
	got, _ := h.discover(with(with(bravia, deafTo("")), late(1.5)), with(with(chromecast, deafTo("")), late(1.5)))
	want(t, got, both())
}

func TestAsksAgain_AnAnswerThatComesVeryLate(t *testing.T) {
	h := newHome(t, goDoes)
	got, _ := h.discover(with(bravia, late(2.8)), with(chromecast, late(2.8)))
	want(t, got, both())
}

func TestAsksAgain_ItReadsWhileItStillSends(t *testing.T) {
	h := newHome(t, goDoes)
	// Another device's answers fill the socket's buffer at once, and these two answer just
	// after, only the first time they're asked: read after the last request, both are lost
	busy := upnp("192.0.2.20", renderer, page(""), func(d *contract.Device) {
		d.MDNS, d.Fill, d.Once = [][]byte{cast{caps: "2052"}.answer()}, true, true
	})
	once := func(d *contract.Device) { d.Late, d.Once = 150*ms, true }
	got, _ := h.discover(busy, with(bravia, once), with(chromecast, once))
	want(t, got, both())
}
