package discover

import (
	"cmp"
	"context"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	drivers "github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// Device is a TV or a speaker found on the network. Its texts are what it says about itself.
type Device struct {
	IP            string
	Kind          string // lg, samsung, androidtv, chromecast, dlna (TVs); sonos, heos, musiccast (speakers)
	Name          string
	Maker         string
	Model         string
	CanCast       bool
	CanControl    bool
	Cast          string   // its Google Cast id, "yes" when it gives none, "" when it's no Cast device with a screen
	AdvertisedMAC string   `json:"-"` // unauthenticated Android mDNS claim; never a saved or verified identity
	Members       []Member `json:"-"` // the other speakers of its group, each confirmed by itself
}

// Member is a speaker found in the group of another, which is listed for them all.
type Member struct {
	IP, Name string
	Bonded   bool // part of another one's room (a stereo pair's second speaker), not a room
}

// AtAddress checks this row or its confirmed group members.
func (d Device) AtAddress(address string) bool {
	return d.IP == address || slices.ContainsFunc(d.Members, func(m Member) bool { return m.IP == address })
}

// Shortfall is what a search couldn't do.
type Shortfall struct {
	// Another program has CastingPort, so the search went out from others, at which a firewall
	// lets no LG TV answer
	PortTaken bool
	// How many addresses were asked only by multicast: as this computer's networks have too many
	// together, others each time, and as a network is too large, always the same ones
	Unasked, Outside int
	TimedOut         bool // the whole search used its time budget
	// Whether anything answered, a TV or not: this computer then does reach others on its network
	Answered bool
}

const (
	discoveryTimeout = 12 * time.Second
	// The two UDP batches finish in about 7.4 s. Optional TCP probes
	// cannot consume the remaining description/confirmation budget.
	portProbeTimeout = 7400 * time.Millisecond
	// How many of the addresses with nothing but a web server are asked at once whether they're a
	// MusicCast. On some networks nearly all accept a connection and never answer, each for
	// speakerDescriptionTimeout. With the other 32, it stays well under the 256 files a program
	// may often have open on macOS.
	webServersAtOnce = 128
	// webServer is the class of those addresses in the order devices are asked: the last.
	webServer = 2
)

// Find looks for TVs and speakers on nets, three ways at once: by SSDP, by mDNS (Google Cast, Android Remote, Sonos and HEOS)
// and at the ports TVs and speakers are controlled at. TVs that can be controlled come first, then those
// that can only be cast to, then speakers, each by address. The error, when neither search
// could ask anything, comes with what the ports told.
func Find(ctx context.Context, nets []Network) (found []Device, short Shortfall, err error) {
	if len(nets) == 0 {
		return nil, short, nil
	}
	caller := ctx
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	probeCtx, stopProbes := context.WithTimeout(ctx, portProbeTimeout)
	defer stopProbes()
	short.Outside = outside(nets)
	var (
		wg              sync.WaitGroup
		said            map[netip.Addr]*heard
		casts           map[netip.Addr]Cast
		androids        map[netip.Addr]Android
		speakerAds      map[netip.Addr]speakerHints
		open            map[netip.Addr]map[int]bool
		ssdpErr, dnsErr error
	)
	wg.Add(3)
	go func() { defer wg.Done(); said, ssdpErr = ssdp(ctx, nets, func() { short.PortTaken = true }) }()
	go func() {
		defer wg.Done()
		var answers []Answer
		answers, short.Unasked, dnsErr = Browse(ctx, nets, CastService, AndroidTVService, SonosService, HEOSService)
		casts = Casts(answers)
		androids = Androids(answers)
		speakerAds = speakerAdvertisements(answers)
	}()
	go func() {
		defer wg.Done()
		defer stopProbes()
		ports := []int{lgPort, samsungPort, androidPort, castPort, sonosPort, heosPort, musicCastPort}
		if len(nets) == 1 && nets[0].Search.Bits() == 32 {
			ports = append(ports, rokuPort)
		}
		open = openPorts(probeCtx, nets, ports...)
	}()
	wg.Wait()
	// Keep the Roku-specific advertisements from their original answering
	// addresses. Relocation of a verified UPnP description can move other
	// service evidence, but cannot establish the ECP identity of a blocked
	// receiver from a claimant's own reply.
	rokuLocations := map[netip.Addr]string{}
	for ip, h := range said {
		if h.roku {
			rokuLocations[ip] = h.rokuLocation
		}
	}
	var described map[netip.Addr]description
	if ctx.Err() == nil {
		described = relocate(ctx, nets, said) // a TV with two addresses, at its description's
	}

	seen := map[netip.Addr]bool{}
	for ip := range said {
		seen[ip] = true
	}
	for ip := range casts {
		seen[ip] = true
	}
	for ip := range androids {
		seen[ip] = true
	}
	for ip := range open {
		seen[ip] = true
	}
	for ip := range speakerAds {
		seen[ip] = true
	}
	var ips []netip.Addr
	for ip := range seen {
		ips = append(ips, ip)
	}
	short.Answered = slices.ContainsFunc(ips, func(ip netip.Addr) bool {
		return !slices.ContainsFunc(nets, func(n Network) bool { return n.Own == ip && !n.far })
	})
	// A common HTTP port must not delay existing TV descriptions or the
	// stronger Sonos and HEOS hints. Keep each class in address order.
	priority := func(ip netip.Addr) int {
		if _, had := casts[ip]; had {
			return 0
		}
		if _, had := androids[ip]; had {
			return 0
		}
		ports := open[ip]
		if said[ip] != nil || ports[lgPort] || ports[samsungPort] || ports[androidPort] || ports[castPort] || ports[rokuPort] {
			return 0
		}
		if _, had := speakerAds[ip]; had || ports[sonosPort] || ports[heosPort] {
			return 1
		}
		return webServer
	}
	slices.SortFunc(ips, func(a, b netip.Addr) int {
		if c := cmp.Compare(priority(a), priority(b)); c != 0 {
			return c
		}
		return a.Compare(b)
	})
	found = make([]Device, len(ips))
	groups := make([]speakerGroup, len(ips))
	slots, webSlots := make(chan struct{}, 32), make(chan struct{}, webServersAtOnce)
	// The deadline bounds network I/O, not the assembly of replies already received.
	// Each worker stops enrichment on cancellation and still classifies the facts it has.
	for i, ip := range ips {
		slots := slots
		if priority(ip) == webServer {
			slots = webSlots
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			h := said[ip]
			if h == nil {
				h = &heard{}
			}
			desc, had := described[ip]
			if h.roku || open[ip][rokuPort] {
				if roku, ok := rokuDescription(ctx, ip, rokuLocations[ip]); ok {
					desc, had = roku, true
				}
			}
			if !had && h.location != "" && ctx.Err() == nil {
				desc = describe(ask(ctx, h.location, ip))
			}
			c, isCast := casts[ip]
			var cast *Cast
			if isCast {
				cast = &c
			}
			cast = setupCast(ctx, ip, cast, open[ip][castPort])
			ports := open[ip]
			// Probe only a matching device description. Don't scan receiver ports
			// across the network or treat an open socket as proof of identity.
			if !h.act && !desc.heos && Allowed(ip.String()) {
				if _, k, ok := receiverProtocol(desc.maker); ok && k.Probe(ctx, ip, k.Port) {
					ports = maps.Clone(ports)
					if ports == nil {
						ports = make(map[int]bool)
					}
					ports[k.Port] = true
				}
			}
			kind := kindOf(h, ports, desc, cast)

			kind, desc, groups[i] = speakerDescription(ctx, ip, kind, desc, open[ip], speakerAds[ip])
			android, advertised := androids[ip]
			if advertised && (kind == "" || kind == "chromecast" || kind == "dlna") {
				kind = "androidtv"
			}
			if kind == "androidtv" && advertised && desc.name == "" {
				desc.name = android.Name
				if cast != nil && desc.model == "" {
					desc.model = cast.Model
				}
			}
			var name, model string
			answered := false
			if ctx.Err() == nil && kind == "samsung" && desc.name == "" && !(cast != nil && cast.Video && cast.Name != "") {
				name, model, answered = samsungInfo(ask(ctx, "http://"+ip.String()+":8001/api/v2/", ip))
			}
			if answered {
				desc.name, desc.model, desc.maker = name, model, "Samsung"
			}
			found[i] = deviceOf(ip, kind, desc, cast)
			if kind == "androidtv" && advertised {
				found[i].AdvertisedMAC = android.AdvertisedMAC
			}
		}()
	}
	wg.Wait()
	short.TimedOut = ctx.Err() == context.DeadlineExceeded && caller.Err() == nil
	found = collapseSpeakerGroups(found, groups)
	slices.SortFunc(found, func(a, b Device) int {
		if c := cmp.Compare(order[a.Kind], order[b.Kind]); c != 0 {
			return c
		}
		first, _ := netip.ParseAddr(a.IP)
		second, _ := netip.ParseAddr(b.IP)
		return first.Compare(second)
	})
	if ssdpErr != nil && dnsErr != nil {
		return found, short, ssdpErr
	}
	return found, short, nil
}

// order is which kinds come first.
var order = map[string]int{"chromecast": 1, "dlna": 1, "sonos": 2, "heos": 2, "musiccast": 2, config.ReceiverKind: 2}

// receiverProtocol checks the description without opening another socket.
func receiverProtocol(maker string) (string, drivers.SpeakerKind, bool) {
	if maker != "" {
		for _, kind := range drivers.SpeakerKinds() {
			k := drivers.AboutSpeaker(kind)
			if k.Probe != nil && k.ProbeMaker != nil && k.ProbeMaker(py.Lower(maker)) {
				return kind, k, true
			}
		}
	}
	return "", drivers.SpeakerKind{}, false
}

// kindOf is the kind of device these tell of, or "". An Android TV that's a Cast device too is
// still an Android TV, and a speaker that is (a Google Home) isn't a TV.
func kindOf(h *heard, open map[int]bool, d description, c *Cast) string {
	maker := py.Lower(d.maker)
	receiver, protocol, recognised := receiverProtocol(maker)
	switch {
	case d.roku:
		return "roku"
	case h.webOS, open[lgPort] && (strings.Contains(maker, "lg") || strings.Contains(h.server, "webos")),
		strings.Contains(maker, "lg electronics") && d.plays:
		return "lg"
	case h.act || d.heos: // a Denon or Yamaha receiver plays too, but it's no TV
		return "heos"
	case recognised && open[protocol.Port]:
		return receiver
	case d.musicCast:
		return "musiccast"
	case strings.Contains(maker, "samsung") || h.samsung || open[samsungPort]:
		return "samsung"
	case strings.Contains(maker, "sonos"):
		return "sonos"
	case open[androidPort]: // Google TV, Sony, Philips, TCL, Hisense, Shield, ...
		return "androidtv"
	case open[lgPort] && !d.plays: // webOS answers here even when no search finds it
		return "lg"
	case c != nil && c.Video: // a Chromecast, a Nest display, a TV with Chromecast built in
		return "chromecast"
	case d.plays:
		return "dlna"
	}
	return ""
}

// deviceOf is the device of a kind at ip, from its description and its Cast answer.
func deviceOf(ip netip.Addr, kind string, d description, c *Cast) Device {
	screen := c != nil && c.Video
	if screen && (kind == "chromecast" || d.name == "") {
		d.name, d.model = cmp.Or(c.Name, d.name), cmp.Or(d.model, c.Model)
		if kind == "chromecast" {
			d.maker = cmp.Or(d.maker, "Google")
		}
	}
	switch {
	case d.name != "":
	case kind == "lg":
		d.name, d.maker = "LG webOS TV", "LG"
	case kind == "androidtv":
		d.name = "Android/Google TV"
	}
	dev := Device{IP: ip.String(), Kind: kind, Name: d.name, Maker: d.maker, Model: d.model}
	// The id goes on an Android TV's line (cast=), so beam cast uses Google Cast for it
	if screen && (kind == "androidtv" || kind == "chromecast") {
		dev.Cast = cmp.Or(c.ID, "yes")
	}
	dev.CanControl = kind == "lg" || kind == "samsung" || kind == "androidtv" || d.roku
	// A sender may advertise both an audio endpoint and a renderer.
	// Follow the registered receiver policy without losing that renderer.
	controlOnly := d.roku || slices.Contains(drivers.SpeakerKinds(), kind) && drivers.AboutSpeaker(kind).ControlOnly
	dev.CanCast = !controlOnly && (d.plays || dev.Cast != "" || kind == "lg" || kind == "samsung")
	return dev
}
