package discover

import (
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// Network is an IPv4 network this computer is directly on, to look for devices in.
type Network struct {
	Own    netip.Addr   // this computer's address on it
	Link   netip.Prefix // all of it
	Search netip.Prefix // what's asked address by address: Link, or the /24 around Own in one too large for that
	start  int          // where in Search to start asking
	far    bool         // a router is between: no multicast gets there
	// Nothing is asked address by address: the multicast alone
	groupOnly bool
}

// maxAddresses bounds a supplied Search prefix. Scan the whole link up to /22,
// or the local /24 of a larger link.
const maxAddresses = 1024

// notLANs are how the interfaces of containers, virtual machines, VPNs and macOS's own links
// (AirDrop, tunnels) start: nobody's TV is there.
var notLANs = []string{"docker", "br-", "veth", "virbr", "podman", "cni", "lxcbr", "vmnet", "vboxnet", "tailscale", "wg", "tun", "zt",
	"utun", "awdl", "llw", "gif", "stf", "anpi", "ap"}

// lans are the only addresses looked at: the private ones, link-local, and TEST-NET-1, which is
// on no real network (the tests' network is made of it; discover.py took it too).
var lans = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("192.0.2.0/24"),
}

// Networks are the private networks this computer is directly on, never a VPN's: nil when Off.
// Each call is for one search, with another place to start in them: the searches by mDNS, by
// SSDP and so on that make it up, given the same networks, ask the same addresses at about the
// same time, and the next search doesn't leave out the same ones (batches).
func Networks() ([]Network, error) {
	if Off() {
		return nil, nil
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var nets []Network
	start := rand.IntN(maxAddresses)
	for _, i := range ifaces {
		addrs, err := i.Addrs()
		if err != nil { // it went away
			continue
		}
		nets = append(nets, networksOf(i.Name, i.Flags, addrs)...)
	}
	for i := range nets {
		nets[i].start = start
	}
	return nets, nil
}

// At is what to search for the one device at addr, an address somebody gave: addr alone, from
// each of this computer's networks it's on (its multicast included, for a device that answers
// only that), or else from the address the way there starts at, as it's behind a router. None
// when Off, or when addr isn't a private address, is this computer's own, or stands for a whole network it's on.
// A loopback address may be asked even when Off (a simulated TV's, say): what's sent there
// never leaves this computer.
func At(addr netip.Addr) ([]Network, error) {
	// Off must short-circuit before the route lookup opens a UDP
	// socket for its source address, even though it sends no packet.
	if (!addr.IsLoopback() && Off()) || route.Remote(addr.String()) {
		return nil, nil
	}
	if addr.Is4() && addr.IsLoopback() {
		one := netip.PrefixFrom(addr, 32)
		return []Network{{Own: netip.AddrFrom4([4]byte{127, 0, 0, 1}), Link: one, Search: one, far: true}}, nil
	}
	nets, err := Networks()
	if err != nil || Off() {
		return nil, err
	}
	return at(addr, nets, sourceFor), nil
}

func at(addr netip.Addr, nets []Network, sourceFor func(netip.Addr) netip.Addr) []Network {
	one := netip.PrefixFrom(addr, 32)
	if !addr.Is4() || !private(one) {
		return nil
	}
	var on []Network
	for _, n := range nets {
		if n.Own == addr {
			return nil
		}
		if n.Link.Contains(addr) {
			if addr == n.Link.Masked().Addr() || !n.Link.Contains(addr.Next()) { // the network's first and last
				return nil
			}
			on = append(on, Network{Own: n.Own, Link: one, Search: one})
		}
	}
	if own := sourceFor(addr); on == nil && own.Is4() && own != addr {
		on = []Network{{Own: own, Link: one, Search: one, far: true}}
	}
	return on
}

// sourceFor is this computer's address on the way to addr, from its routes: nothing is sent.
func sourceFor(addr netip.Addr) netip.Addr {
	c, err := net.Dial("udp4", netip.AddrPortFrom(addr, 9).String())
	if err != nil {
		return netip.Addr{}
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
}

// networksOf are the networks to search that one interface is on.
func networksOf(name string, flags net.Flags, addrs []net.Addr) []Network {
	// A VPN's interface is point to point, whatever its name
	if route.Tunnel(name) || flags&net.FlagUp == 0 || flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
		return nil
	}
	for _, p := range notLANs {
		if strings.HasPrefix(name, p) {
			return nil
		}
	}
	var nets []Network
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		own, ok := netip.AddrFromSlice(ipn.IP)
		bits, size := ipn.Mask.Size()
		own = own.Unmap()
		if !ok || !own.Is4() || size != 32 || bits > 30 || !private(netip.PrefixFrom(own, bits)) {
			continue
		}
		n := Network{Own: own, Link: netip.PrefixFrom(own, bits).Masked()}
		if n.Search = n.Link; bits < 22 {
			n.Search = netip.PrefixFrom(own, 24).Masked()
		}
		nets = append(nets, n)
	}
	return nets
}

// outside is how many addresses of nets a search doesn't ask one by one, as their network is too
// large: only those around this computer's own are (Search). Each network counts once, though two
// of this computer's interfaces are on it.
func outside(nets []Network) int {
	asked := map[netip.Prefix]map[netip.Addr]bool{} // by network: this computer's own too
	for _, n := range nets {
		if n.check() != nil || n.Search == n.Link {
			continue
		}
		link := n.Link.Masked()
		if asked[link] == nil {
			asked[link] = map[netip.Addr]bool{}
		}
		asked[link][n.Own] = true
		for _, a := range n.hosts() {
			asked[link][a] = true
		}
	}
	count := 0
	for link, a := range asked {
		count += 1<<(32-link.Bits()) - 2 - len(a) // but its first and last
	}
	return count
}

// private says whether all of p is in one of lans.
func private(p netip.Prefix) bool {
	for _, l := range lans {
		if p.Bits() >= l.Bits() && l.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

var errNetwork = errors.New("not a network to search")

// check is an error unless n is one that networksOf could have made, as far as it matters to a
// search: the addresses are IPv4, and not too many.
func (n Network) check() error {
	if !n.Own.Is4() || !n.Link.IsValid() || !n.Search.IsValid() || !n.Search.Addr().Is4() || 1<<(32-n.Search.Bits()) > maxAddresses {
		return errNetwork
	}
	return nil
}

// hosts are n's addresses to ask: not this computer's own, nor the network's first and last.
// None of one that fails check.
func (n Network) hosts() []netip.Addr {
	if n.check() != nil || n.groupOnly {
		return nil
	}
	if n.Search.Bits() == 32 { // the one somebody gave (At)
		return []netip.Addr{n.Search.Addr()}
	}
	var hosts []netip.Addr
	for a := n.Search.Masked().Addr().Next(); n.Search.Contains(a.Next()); a = a.Next() {
		if a != n.Own {
			hosts = append(hosts, a)
		}
	}
	return hosts
}
