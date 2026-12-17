//go:build linux || darwin

package discover

import (
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// What answers on the network is believed only about itself.

func TestTrust_ADescriptionComesFromTheDeviceThatAnswered(t *testing.T) {
	h := newHome(t, goDoes)
	victim := contract.Device{IP: "192.0.2.25", Pages: map[string]contract.Page{"/dd.xml": page(description("Lured", "Sony", "X"))}}
	elsewhere := "http://192.0.2.25:49152/dd.xml"
	got, heard := h.discover(victim,
		contract.Device{IP: "192.0.2.9", SSDP: []contract.SSDP{{ST: renderer, Location: elsewhere}}},
		upnp("192.0.2.10", renderer, contract.Page{Status: 302, Headers: map[string]string{"Location": elsewhere}}),
		contract.Device{IP: "192.0.2.11", SSDP: []contract.SSDP{{ST: renderer, Location: "file:///etc/passwd"}}},
		contract.Device{IP: "192.0.2.12", SSDP: []contract.SSDP{{ST: renderer, Location: "http://192.0.2.12@192.0.2.25:49152/dd.xml"}}})
	want(t, got, nil)
	if len(heard["192.0.2.25"].HTTP) > 0 {
		t.Errorf("192.0.2.25 was asked for %q", heard["192.0.2.25"].HTTP)
	}
	if got := heard["192.0.2.10"].HTTP; !slices.Equal(got, []string{"/dd.xml"}) { // it was asked, and not followed
		t.Errorf("192.0.2.10 was asked for %q", got)
	}
}

func TestTrust_ADescriptionIsReadToALimit(t *testing.T) {
	h := newHome(t, goDoes)
	// 256 KiB: the services past it are never seen, so it isn't a renderer
	endless := strings.Replace(description("Endless", "Sony", "X"), "<serviceList>", strings.Repeat(" ", 256*1024)+"<serviceList>", 1)
	got, heard := h.discover(upnp("192.0.2.9", renderer, page(endless)))
	want(t, got, nil)
	if got := heard["192.0.2.9"].HTTP; !slices.Equal(got, []string{"/dd.xml"}) {
		t.Errorf("192.0.2.9 was asked for %q", got)
	}
}

func TestTrust_ACastDevicesOwnWordsAreCleanedAndCut(t *testing.T) {
	h := newHome(t, goDoes)
	// Its name and model come in its mDNS answer: no control characters, 128 characters
	got, _ := h.discover(castDevice("192.0.2.9", cast{name: "\x1b[2JDen\n TV\x07", model: "\x1b]0;x\x07TV"}),
		castDevice("192.0.2.10", cast{name: "\x1b[2J" + strings.Repeat("n", 200)}))
	want(t, got, []found{dev("192.0.2.9", "chromecast", "[2JDen TV", "Google", "]0;xTV", castAs(castID)),
		dev("192.0.2.10", "chromecast", "[2J"+strings.Repeat("n", 125), "Google", "Chromecast", castAs(castID))})
}

func TestTrust_ADescriptionWithOddHeaders(t *testing.T) {
	h := newHome(t, goDoes)
	// A length that's wrong, twice there or no number, and a name with a space in it
	for _, headers := range []map[string]string{{"Content-Length": "99999"}, {"Content-Length": "x"}, {"Content-Length": "-1"},
		{"Content-length": "7, 7"}, {"X Y": "z"}, {"Transfer-Encoding": "identity"}} {
		got, _ := h.discover(upnp("192.0.2.9", renderer, contract.Page{Body: description("Bravia", "Sony", "KD-55"), Headers: headers}))
		if len(got) != 1 || got[0] != braviaFound {
			t.Errorf("with %v: found %+v", headers, got)
		}
	}
}

func TestTrust_LongNamesAreCut(t *testing.T) {
	h := newHome(t, goDoes)
	n := func(c string, times int) string { return strings.Repeat(c, times) }
	got, _ := h.discover(upnp("192.0.2.9", renderer, page(description(n("n", 200), n("m", 200), n("o", 200)))),
		contract.Device{IP: "192.0.2.11", HTTPPort: 8001, Pages: map[string]contract.Page{"/api/v2/": page(samsungAPI(n("s", 200), n("t", 200)))}})
	want(t, got, []found{dev("192.0.2.11", "samsung", n("s", 128), "Samsung", n("t", 128), control),
		dev("192.0.2.9", "dlna", n("n", 128), n("m", 128), n("o", 128))})
}

func TestTrust_JunkStopsNothing(t *testing.T) {
	h := newHome(t, goDoes)
	got, _ := h.discover(contract.Device{IP: "192.0.2.10", MDNS: [][]byte{unhex("0000840000000001")}},
		contract.Device{IP: "192.0.2.11", MDNS: [][]byte{unhex("00008400000000010000" + "0000c00c")}},
		contract.Device{IP: "192.0.2.12", HTTPPort: 8001, Pages: map[string]contract.Page{"/api/v2/": page(strings.Repeat("[", 200_000))}},
		upnp("192.0.2.13", renderer, contract.Page{Status: 500}), bravia)
	want(t, got, []found{dev("192.0.2.12", "samsung", "", "", "", control), braviaFound})
}

func unhex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}
