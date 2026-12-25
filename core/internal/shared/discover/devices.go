package discover

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"time"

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
	short.Outside = outside(nets)
	c, err := collect(ctx, nets, &short)
	if ctx.Err() == nil {
		c.described = relocate(ctx, nets, c.said) // a TV with two addresses, at its description's
	}
	short.Answered = slices.ContainsFunc(c.addresses(), func(ip netip.Addr) bool {
		return !slices.ContainsFunc(nets, func(n Network) bool { return n.Own == ip && !n.far })
	})
	found = c.identify(ctx)
	short.TimedOut = ctx.Err() == context.DeadlineExceeded && caller.Err() == nil
	slices.SortFunc(found, func(a, b Device) int {
		if c := cmp.Compare(order[a.Kind], order[b.Kind]); c != 0 {
			return c
		}
		first, _ := netip.ParseAddr(a.IP)
		second, _ := netip.ParseAddr(b.IP)
		return first.Compare(second)
	})
	return found, short, err
}

// order is which kinds come first.
var order = map[string]int{"chromecast": 1, "dlna": 1, "sonos": 2, "heos": 2, "musiccast": 2, config.ReceiverKind: 2}
