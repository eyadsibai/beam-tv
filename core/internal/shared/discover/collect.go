package discover

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"sync"
)

// Collecting: what answers on the network, and what it says unasked. It tells nothing about who that is.

// candidates are the addresses where something answered, with what was seen there.
type candidates struct {
	said     map[netip.Addr]*heard
	casts    map[netip.Addr]Cast
	androids map[netip.Addr]Android
	speakers map[netip.Addr]speakerHints
	open     map[netip.Addr]map[int]bool
	// The Roku-specific advertisements from their original answering
	// addresses. Relocation of a verified UPnP description can move other
	// service evidence, but cannot establish the ECP identity of a blocked
	// receiver from a claimant's own reply.
	rokuLocations map[netip.Addr]string
	described     map[netip.Addr]description // those that relocate has read already
}

// collect asks nets three ways at once. The error, when neither search could ask anything, comes with what the
// ports told.
func collect(ctx context.Context, nets []Network, short *Shortfall) (c candidates, err error) {
	probeCtx, stopProbes := context.WithTimeout(ctx, portProbeTimeout)
	defer stopProbes()
	var (
		wg              sync.WaitGroup
		ssdpErr, dnsErr error
	)
	wg.Add(3)
	go func() { defer wg.Done(); c.said, ssdpErr = ssdp(ctx, nets, func() { short.PortTaken = true }) }()
	go func() {
		defer wg.Done()
		var answers []Answer
		answers, short.Unasked, dnsErr = Browse(ctx, nets, CastService, AndroidTVService, SonosService, HEOSService)
		c.casts = Casts(answers)
		c.androids = Androids(answers)
		c.speakers = speakerAdvertisements(answers)
	}()
	go func() {
		defer wg.Done()
		defer stopProbes()
		ports := []int{lgPort, samsungPort, androidPort, castPort, sonosPort, heosPort, musicCastPort}
		if len(nets) == 1 && nets[0].Search.Bits() == 32 {
			ports = append(ports, rokuPort)
		}
		c.open = openPorts(probeCtx, nets, ports...)
	}()
	wg.Wait()
	c.rokuLocations = map[netip.Addr]string{}
	for ip, h := range c.said {
		if h.roku {
			c.rokuLocations[ip] = h.rokuLocation
		}
	}
	if ssdpErr != nil && dnsErr != nil {
		err = ssdpErr
	}
	return c, err
}

// others is whether any candidate isn't this computer itself.
func (c candidates) others(nets []Network) bool {
	return slices.ContainsFunc(c.addresses(), func(ip netip.Addr) bool {
		return !slices.ContainsFunc(nets, func(n Network) bool { return n.Own == ip && !n.far })
	})
}

// addresses are the candidates', in the order they're asked.
func (c candidates) addresses() (ips []netip.Addr) {
	seen := map[netip.Addr]bool{}
	for ip := range c.said {
		seen[ip] = true
	}
	for ip := range c.casts {
		seen[ip] = true
	}
	for ip := range c.androids {
		seen[ip] = true
	}
	for ip := range c.open {
		seen[ip] = true
	}
	for ip := range c.speakers {
		seen[ip] = true
	}
	for ip := range seen {
		ips = append(ips, ip)
	}
	slices.SortFunc(ips, func(a, b netip.Addr) int {
		if n := cmp.Compare(c.priority(a), c.priority(b)); n != 0 {
			return n
		}
		return a.Compare(b)
	})
	return ips
}

// priority is an address's class. A common HTTP port must not delay existing TV descriptions or the
// stronger Sonos and HEOS hints. Keep each class in address order.
func (c candidates) priority(ip netip.Addr) int {
	if _, had := c.casts[ip]; had {
		return 0
	}
	if _, had := c.androids[ip]; had {
		return 0
	}
	ports := c.open[ip]
	if c.said[ip] != nil || ports[lgPort] || ports[samsungPort] || ports[androidPort] || ports[castPort] || ports[rokuPort] {
		return 0
	}
	if _, had := c.speakers[ip]; had || ports[sonosPort] || ports[heosPort] {
		return 1
	}
	return webServer
}
