package discover

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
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
	Cast          string // its Google Cast id, "yes" when it gives none, "" when it's no Cast device with a screen
	AdvertisedMAC string `json:"-"` // unauthenticated Android mDNS claim; never a saved or verified identity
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
}

const (
	discoveryTimeout = 12 * time.Second
	// The two UDP batches finish in about 7.4 s. Optional TCP probes
	// cannot consume the remaining description/confirmation budget.
	portProbeTimeout = 7400 * time.Millisecond
)

// Find looks for TVs and speakers on nets, three ways at once: by SSDP, by mDNS (Google Cast and Android Remote)
// and at the ports TVs are controlled at. TVs that can be controlled come first, then those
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
		open            map[netip.Addr]map[int]bool
		ssdpErr, dnsErr error
	)
	wg.Add(3)
	go func() { defer wg.Done(); said, ssdpErr = ssdp(ctx, nets, func() { short.PortTaken = true }) }()
	go func() {
		defer wg.Done()
		var answers []Answer
		answers, short.Unasked, dnsErr = Browse(ctx, nets, CastService, AndroidTVService)
		casts = Casts(answers)
		androids = Androids(answers)
	}()
	go func() {
		defer wg.Done()
		defer stopProbes()
		open = openPorts(probeCtx, nets, lgPort, samsungPort, androidPort, castPort)
	}()
	wg.Wait()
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
	var ips []netip.Addr
	for ip := range seen {
		ips = append(ips, ip)
	}
	slices.SortFunc(ips, netip.Addr.Compare)
	found = make([]Device, len(ips))
	slots := make(chan struct{}, 32)
	// The deadline bounds network I/O, not the assembly of replies already received.
	// Each worker stops enrichment on cancellation and still classifies the facts it has.
	for i, ip := range ips {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			h := said[ip]
			if h == nil {
				h = &heard{}
			}
			desc, had := described[ip]
			if !had && h.location != "" && ctx.Err() == nil {
				desc = describe(ask(ctx, h.location, ip))
			}
			c, isCast := casts[ip]
			var cast *Cast
			if isCast {
				cast = &c
			}
			cast = setupCast(ctx, ip, cast, open[ip][castPort])
			kind := kindOf(h, open[ip], desc, cast)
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
	found = slices.DeleteFunc(found, func(d Device) bool { return d.Kind == "" })
	slices.SortStableFunc(found, func(a, b Device) int { return cmp.Compare(order[a.Kind], order[b.Kind]) })
	if ssdpErr != nil && dnsErr != nil {
		return found, short, ssdpErr
	}
	return found, short, nil
}

// order is which kinds come first.
var order = map[string]int{"chromecast": 1, "dlna": 1, "sonos": 2, "heos": 2, "musiccast": 2}

// kindOf is the kind of device these tell of, or "". An Android TV that's a Cast device too is
// still an Android TV, and a speaker that is (a Google Home) isn't a TV.
func kindOf(h *heard, open map[int]bool, d description, c *Cast) string {
	maker := py.Lower(d.maker)
	switch {
	case h.webOS, open[lgPort] && (strings.Contains(maker, "lg") || strings.Contains(h.server, "webos")),
		strings.Contains(maker, "lg electronics") && d.plays:
		return "lg"
	case h.act || d.heos: // a Denon or Yamaha receiver plays too, but it's no TV
		return "heos"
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
	dev.CanControl = kind == "lg" || kind == "samsung" || kind == "androidtv"
	dev.CanCast = d.plays || dev.Cast != "" || kind == "lg" || kind == "samsung"
	return dev
}
