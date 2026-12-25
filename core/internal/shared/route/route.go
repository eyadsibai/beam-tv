// Package route describes how the selected TV can be reached. It never
// resolves a name just to guess the route, or sends a network probe.
package route

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
)

// Path is the evidence reported to status, independent of the network address range.
type Path string

const (
	Direct    Path = "direct"
	Routed    Path = "routed"
	Tailscale Path = "tailscale"
	Unknown   Path = "unknown"
)

func (p Path) Remote() bool { return p == Tailscale || p == Routed }

var ErrMedia = errors.New("this TV uses a remote route. Run Rimokon at home to serve files, convert video or share a screen, or open an app on the TV")
var ErrWake = errors.New("this TV uses a remote route. Wake-on-LAN needs a machine on the TV's network")

type link struct {
	name   string
	prefix netip.Prefix
}

// Tunnel rejects tunnel links for discovery, even those whose owner
// cannot be inferred (a macOS utun can also be a local Apple service).
func Tunnel(iface string) bool {
	return strings.HasPrefix(iface, "utun") || vpn(iface) != Unknown
}

func vpn(name string) Path {
	switch {
	case strings.HasPrefix(name, "tailscale"):
		return Tailscale
	case strings.HasPrefix(name, "wg"), strings.HasPrefix(name, "tun"), strings.HasPrefix(name, "zt"):
		return Routed
	}
	return Unknown
}

func classify(dst, src netip.Addr, links []link) Path {
	for _, l := range links {
		if !src.IsValid() || src != l.prefix.Addr() {
			continue
		}
		if p := vpn(l.name); p.Remote() {
			return p
		}
		switch {
		case strings.HasPrefix(l.name, "utun"):
			return Unknown
		case l.prefix.Contains(dst):
			return Direct
		}
	}
	return Unknown
}

var inspect = pathFor

// Ask the kernel for the selected source address. Connect on a UDP socket
// sends no datagram. Other routes, including ambiguous utun, stay unknown.
func pathFor(dst netip.Addr) Path {
	c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(dst, 9)))
	if err != nil {
		return Unknown
	}
	src := c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	c.Close()
	interfaces, err := net.Interfaces()
	if err != nil {
		return Unknown
	}
	// Look at the route chosen for this destination. A tunnel's
	// presence alone is irrelevant on a split network.
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err == nil && p.Addr() == src {
				return classify(dst, src, []link{{i.Name, p}})
			}
		}
	}
	return Unknown
}

// To is per operation. Neither a CGNAT address nor a name proves a VPN.
func To(host string, explicit bool) Path {
	if explicit {
		return Routed
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.IsValid() || addr.IsUnspecified() || addr.IsMulticast() {
		return Unknown
	}
	if addr.IsLoopback() {
		return Direct
	}
	return inspect(addr.Unmap())
}

// Selected carries the owner's explicit choice to legacy driver entry
// points which only receive a host. It cannot turn a remote route local.
const Selected = "RIMOKON_REMOTE_HOST"

func Marked(host string) bool { return host != "" && host == os.Getenv(Selected) }

func Remote(host string) bool {
	return host != "" && To(host, Marked(host)).Remote()
}
