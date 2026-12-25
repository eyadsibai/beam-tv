package discover

import (
	"cmp"
	"context"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"

	drivers "github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

// Identifying: each address that answered is asked who it is. What it said in the search is a claim.

// identify asks each candidate who it is. A device that's part of another is listed with that one.
func (c candidates) identify(ctx context.Context) []Device {
	ips := c.addresses()
	var wg sync.WaitGroup
	devices := make([]Device, len(ips))
	groups := make([]speakerGroup, len(ips))
	slots, webSlots := make(chan struct{}, 32), make(chan struct{}, webServersAtOnce)
	// The deadline bounds network I/O, not the assembly of replies already received.
	// Each worker stops enrichment on cancellation and still classifies the facts it has.
	for i, ip := range ips {
		slots := slots
		if c.priority(ip) == webServer {
			slots = webSlots
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			devices[i], groups[i] = c.at(ctx, ip)
		}()
	}
	wg.Wait()
	return collapseSpeakerGroups(devices, groups)
}

// at asks the candidate at ip who it is.
func (c candidates) at(ctx context.Context, ip netip.Addr) (dev Device, group speakerGroup) {
	h := c.said[ip]
	if h == nil {
		h = &heard{}
	}
	desc, had := c.described[ip]
	if h.roku || c.open[ip][rokuPort] {
		if roku, ok := rokuDescription(ctx, ip, c.rokuLocations[ip]); ok {
			desc, had = roku, true
		}
	}
	if !had && h.location != "" && ctx.Err() == nil {
		desc = describe(ask(ctx, h.location, ip))
	}
	advert, isCast := c.casts[ip]
	var cast *Cast
	if isCast {
		cast = &advert
	}
	cast = setupCast(ctx, ip, cast, c.open[ip][castPort])
	ports := c.open[ip]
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

	kind, desc, group = speakerDescription(ctx, ip, kind, desc, c.open[ip], c.speakers[ip])
	android, advertised := c.androids[ip]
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
	dev = deviceOf(ip, kind, desc, cast)
	if kind == "androidtv" && advertised {
		dev.AdvertisedMAC = android.AdvertisedMAC
	}
	return dev, group
}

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
