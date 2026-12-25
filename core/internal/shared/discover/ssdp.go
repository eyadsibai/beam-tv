package discover

import (
	"context"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// What's asked for by SSDP (UPnP discovery): anything that plays video, and four makers' own.
// Denon's "HEOS CLI Protocol Specification" (2, Connection) and Roku ECP give the last two.
var searchTargets = []string{
	"urn:schemas-upnp-org:device:MediaRenderer:1",
	"urn:lge-com:service:webos-second-screen:1",
	"urn:samsung.com:device:RemoteControlReceiver:1",
	"urn:schemas-denon-com:device:ACT-Denon:1",
	"roku:ecp",
}

// ssdpSweep asks as often, and listens as long, as mdnsSweep. A device may take a second to
// answer (MX), and some take longer.
var ssdpSweep = sweep{group: netip.MustParseAddrPort("239.255.255.250:1900"), ttl: 2,
	rounds: 3, every: 300 * time.Millisecond, wait: 2800 * time.Millisecond}

// searchRequest asks for one kind of device (UPnP Device Architecture 1.1, 1.3.2).
func searchRequest(target string) []byte {
	return []byte("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\n" +
		"MX: 1\r\nST: " + target + "\r\n\r\n")
}

// heard is what one device's answers to SSDP said.
type heard struct {
	location            string // of its description: its own word, not to be trusted
	id                  string // the device id (USN's uuid) of the answer location is from
	server              string // in lower case
	webOS, samsung, act bool   // it answered to LG's, Samsung's or Denon's search
	roku                bool
	rokuLocation        string // LOCATION from its own Roku advertisement
}

var (
	locationRe = regexp.MustCompile(`(?im)^location:\s*(\S+)`)
	stRe       = regexp.MustCompile(`(?im)^st:\s*(\S+)`)
	usnRe      = regexp.MustCompile(`(?im)^usn:\s*(\S+)`)
	serverRe   = regexp.MustCompile(`(?im)^server:\s*(.+?)\s*$`)
)

// add notes one answer.
func (h *heard) add(data []byte) {
	text := py.DecodeIgnore(data)
	first := func(re *regexp.Regexp) string {
		if m := re.FindStringSubmatch(text); m != nil {
			return m[1]
		}
		return ""
	}
	st := first(stRe)
	low := py.Lower(st)
	h.webOS = h.webOS || strings.Contains(low, "webos-second-screen")
	h.samsung = h.samsung || strings.Contains(low, "samsung.com")
	h.act = h.act || strings.Contains(low, "urn:schemas-denon-com:device:act-denon:1")
	server := py.Lower(first(serverRe))
	if server != "" {
		h.server = server
	}
	if low == "roku:ecp" || strings.HasPrefix(server, "roku/") {
		h.roku = true
		if location := first(locationRe); location != "" {
			h.rokuLocation = location
		}
	}
	// The renderer's description is the one to read: it lists AVTransport
	if l := first(locationRe); l != "" && (h.location == "" || strings.Contains(st, "MediaRenderer")) {
		h.location, h.id = l, deviceID(data)
	}
}

// deviceID is the device id an answer gives: its USN up to the "::" before the type (UPnP
// Device Architecture 1.1, 1.1.4), "" for none.
func deviceID(data []byte) string {
	m := usnRe.FindSubmatch(data)
	if m == nil {
		return ""
	}
	id, _, _ := strings.Cut(string(m[1]), "::")
	return id
}

// CastingPort is the one Beam serves videos from (DLNA_PORT). An LG TV answers a search from
// another port than it was asked at, which a firewall lets in only at a port open to the TV:
// this one, once `beam firewall` has run.
func CastingPort() int {
	if p, err := strconv.Atoi(os.Getenv("DLNA_PORT")); err == nil && p > 0 && p < 65536 {
		return p
	}
	return 8765
}

// ssdp asks every device on nets by SSDP: what each that answered said, by its address. taken
// is called when another program has the casting port. An error means that nothing could be asked.
func ssdp(ctx context.Context, nets []Network, taken func()) (map[netip.Addr]*heard, error) {
	s := ssdpSweep
	s.port, s.taken = CastingPort(), taken
	for _, t := range searchTargets {
		s.packets = append(s.packets, searchRequest(t))
	}
	found := map[netip.Addr]*heard{}
	err := s.run(ctx, nets, func(from netip.Addr, data []byte) {
		if found[from] == nil {
			if len(found) >= maxAnswers { // more than a home has: something makes them up
				return
			}
			found[from] = &heard{}
		}
		found[from].add(data)
	})
	return found, err
}
