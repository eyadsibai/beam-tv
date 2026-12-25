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

var ErrMedia = errors.New("this TV uses a remote route. Run Rimokon at home to serve files, convert video or share a screen, or use the TV’s own app. If the TV can reach this computer through your router, set remote = false under that TV in config.toml")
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
// The TOML reader gives us "1", "0" and "" for true, false and unset.
// A home router may carry return traffic over the very same tunnel.
func To(host, setting string) Path {
	switch setting {
	case "0":
		return Direct
	case "1":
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

// Selected and Local carry this invocation's exact host to drivers and
// children which receive only an address. Clear both when changing selection.
const Selected = "RIMOKON_REMOTE_HOST"
const Local = "RIMOKON_LOCAL_HOST"

func Marked(host string) bool { return host != "" && host == os.Getenv(Selected) }

func Remote(host string) bool {
	if host == "" {
		return false
	}
	if Marked(host) {
		return true
	}
	if host == os.Getenv(Local) {
		return false
	}
	return To(host, "").Remote()
}
