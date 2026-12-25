//go:build linux || darwin

package discover

import (
	"encoding/hex"
	"maps"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// heardAs is what a device heard of a kind, as (how, what) pairs.
func searches(h contract.Heard) map[[2]string]bool {
	got := map[[2]string]bool{}
	for _, s := range h.SSDP {
		got[[2]string{s.How, s.ST}] = true
	}
	return got
}

func questions(h contract.Heard) map[[2]string]bool {
	got := map[[2]string]bool{}
	for _, q := range h.MDNS {
		got[[2]string{q.How, hex.EncodeToString(q.Data)}] = true
	}
	return got
}

func houseHome(t *testing.T) *home {
	h := newHome(t)
	h.write("[tv.living]\nkind = 'lg'\nhost = '192.0.2.10'\n[speaker.arc]\nkind = 'sonos'\nhost = '192.0.2.16'\n")
	return h
}

func TestHouse_EveryKindAsJSON(t *testing.T) {
	h := houseHome(t)
	r := h.beam(house, "discover", "--json")
	want(t, decode(t, r.Out), houseFound)
	// ... and as jq lays it out, two spaces a level, its text as it is
	r.Want(0, asJQ(t, houseFound), searching)
	all := map[[2]string]bool{}
	for _, how := range []string{"multicast", "unicast"} {
		for _, st := range []string{renderer, webos, samsung, heos, "roku:ecp"} {
			all[[2]string{how, st}] = true
		}
	}
	for _, ip := range []string{"192.0.2.9", "192.0.2.10"} {
		if got := searches(r.Heard[ip]); !maps.Equal(got, all) {
			t.Errorf("%s heard %v, want %v", ip, got, all)
		}
	}
	// All four service questions: PTR, class IN, asking for direct answers.
	wantQuestions := map[[2]string]bool{}
	for _, how := range []string{"multicast", "unicast"} {
		for _, q := range [][]byte{castQuestion, androidQuestion, sonosQuestion, heosQuestion} {
			wantQuestions[[2]string{how, hex.EncodeToString(q)}] = true
		}
	}
	if got := questions(r.Heard["192.0.2.14"]); !maps.Equal(got, wantQuestions) {
		t.Errorf("192.0.2.14 was asked %v", got)
	}
}

func TestHouse_EveryKindAsText(t *testing.T) {
	h := houseHome(t)
	r := h.beam(house, "discover")
	// For people: the spaces `column` may leave at a line's end aren't part of it
	var out strings.Builder
	for line := range strings.Lines(r.Out) {
		out.WriteString(strings.TrimRight(line, " \t\n") + "\n")
	}
	r.Out = out.String()
	r.Want(0, houseText, searching)
}

func TestSetUpAs_ASpeakerOfAnyKindAndNeverATVAtItsAddress(t *testing.T) {
	h := newHome(t)
	h.write("[speaker.den]\nkind = 'heos'\nhost = '192.0.2.17'\npid = '5'\n[speaker.study]\nkind = 'musiccast'\nhost = '192.0.2.18'\n[tv.wrong]\nkind = 'lg'\nhost = '192.0.2.17'\n[speaker.odd]\nkind = 'heos'\nhost = '192.0.2.9'\n")
	got, _ := h.discover(bravia, house[8], house[9])
	as := map[string][2]string{}
	for _, d := range got {
		as[d.IP] = [2]string{d.Kind, d.SetupAs}
	}
	if w := map[string][2]string{"192.0.2.9": {"dlna", ""}, "192.0.2.17": {"heos", "den"}, "192.0.2.18": {"musiccast", "study"}}; !maps.Equal(as, w) {
		t.Errorf("found %v, want %v", as, w)
	}
}

// Devices that show what they are by one thing only, in one house: a search takes seconds.
func TestRecognised_ByOneThingAlone(t *testing.T) {
	h := newHome(t)
	denon := "<deviceType>urn:schemas-denon-com:device:ACT-Denon:1</deviceType>"
	pages := map[string]contract.Page{"/right.xml": page(description("The renderer", "Denon", "")),
		"/other.xml": page(description("Not this one", "Denon", ""))}
	right, act := contract.SSDP{ST: renderer, Location: "/right.xml"}, contract.SSDP{ST: heos, Location: "/other.xml"}
	lateRight, lateAct := right, act
	lateRight.Late, lateAct.Late = 300*ms, 300*ms
	group := cast{uid: strings.Repeat("e", 32), name: "Everywhere", model: "Google Home", caps: "2052"}.answer()
	got, _ := h.discover(
		upnp("192.0.2.9", renderer, page(description("By maker", "LG Electronics", ""))),
		upnp("192.0.2.10", renderer, page(description("By maker and port", "LGE", "")), tcp(3001)),
		upnp("192.0.2.11", renderer, page(description("By server and port", "", "")), server("WebOS/4.1.0 UPnP/1.0"), tcp(3001)),
		with(chromecast, func(d *contract.Device) { d.IP, d.TCP = "192.0.2.12", []int{3001} }), // an LG TV with Google Cast built in
		upnp("192.0.2.13", renderer, page(description("By maker", "Samsung Electronics", ""))),
		upnp("192.0.2.14", samsung, page(description("By what it answers to", "", ""))),
		upnp("192.0.2.15", renderer, page(describe("By its description", "Marantz", "", denon, "AVTransport", "RenderingControl"))),
		// The renderer's description is the one read, whichever answer comes first
		contract.Device{IP: "192.0.2.16", SSDP: []contract.SSDP{right, lateAct}, Pages: pages},
		contract.Device{IP: "192.0.2.17", SSDP: []contract.SSDP{lateRight, act}, Pages: pages},
		upnp("192.0.2.18", renderer, page(describe("Télé du salon", "Société", "", "<modelDescription>A TV</modelDescription>",
			"AVTransport", "RenderingControl"))),
		contract.Device{IP: "192.0.2.19", MDNS: [][]byte{group, cast{}.answer()}}) // two Cast devices at one address: the one with a screen
	want(t, got, []found{
		dev("192.0.2.9", "lg", "By maker", "LG Electronics", "", control),
		dev("192.0.2.10", "lg", "By maker and port", "LGE", "", control),
		dev("192.0.2.11", "lg", "By server and port", "", "", control),
		dev("192.0.2.12", "lg", "Den TV", "", "Chromecast", control),
		dev("192.0.2.13", "samsung", "By maker", "Samsung Electronics", "", control),
		dev("192.0.2.14", "samsung", "By what it answers to", "", "", control),
		dev("192.0.2.18", "dlna", "Télé du salon", "Société", "A TV"),
		dev("192.0.2.19", "chromecast", "Den TV", "Google", "Chromecast", castAs(castID)),
		dev("192.0.2.15", "heos", "By its description", "Marantz", ""),
		dev("192.0.2.16", "heos", "The renderer", "Denon", ""),
		dev("192.0.2.17", "heos", "The renderer", "Denon", ""),
	})
}
