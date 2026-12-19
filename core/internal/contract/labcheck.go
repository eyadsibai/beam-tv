//go:build linux || darwin

package contract

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
)

// The lab's check (lab_linux.go): whether the network a lab is in can reach past itself. It
// looks at what the namespace has, as `ip` shows it, not at what the lab asked for:
//
//   - every interface is loopback or a dummy (no Ethernet, Wi-Fi, bridge, tunnel or veth);
//   - every address is loopback, in TEST-NET-1 (192.0.2.0/24, which no real network uses) or
//     IPv6 link-local (which can't leave a dummy);
//   - every route is to those, or to multicast, and there's no default one;
//   - none of the host's name-service sockets answers: asked a .local name, avahi, resolved or
//     nscd would look it up on the host's own network, whatever namespace asked.

// labLink is an interface, as `ip -j -d addr` shows it.
type labLink struct {
	Name string `json:"ifname"`
	Type string `json:"link_type"`
	Info struct {
		Kind string `json:"info_kind"`
	} `json:"linkinfo"`
	Addrs []struct {
		Local string `json:"local"`
	} `json:"addr_info"`
}

// labRoute is a route, as `ip -j route show table all` shows it.
type labRoute struct {
	Dst     string `json:"dst"`
	Dev     string `json:"dev"`
	Type    string `json:"type"`
	Gateway string `json:"gateway"`
}

// hostSockets are the daemons that would look up a .local name for a process on the host's
// network (mDNSResponder's is /var/run/mdnsd, where it's the system's mDNS; winbind's looks up
// NetBIOS names there).
var hostSockets = []string{"/run/avahi-daemon/socket", "/var/run/avahi-daemon/socket", "/run/dbus/system_bus_socket",
	"/var/run/dbus/system_bus_socket", "/run/systemd/resolve/io.systemd.Resolve", "/run/nscd/socket", "/run/mdnsd",
	"/var/run/mdnsd", "/run/samba/winbindd/pipe", "/var/run/samba/winbindd/pipe"}

// labNets are where a route may go.
var labNets = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), testNet, netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("::1/128"), netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("ff00::/8")}

// whyNotSealed is what lets the network reach past itself, or nil. answers is whether a Unix
// socket at that path answers.
func whyNotSealed(links []labLink, routes []labRoute, answers func(path string) bool) error {
	if len(links) == 0 {
		return errors.New("no interfaces were read")
	}
	for _, l := range links {
		if l.Type != "loopback" && l.Info.Kind != "dummy" {
			return fmt.Errorf("interface %s isn't loopback or a dummy", l.Name)
		}
		for _, a := range l.Addrs {
			ip, err := netip.ParseAddr(a.Local)
			if err != nil {
				return fmt.Errorf("interface %s has an address that can't be read: %q", l.Name, a.Local)
			}
			if !(rules{lab: true}).mayHave(ip) {
				return fmt.Errorf("interface %s has %s, outside loopback, %s and IPv6 link-local", l.Name, ip, testNet)
			}
		}
	}
	for _, r := range routes {
		dst, err := netip.ParsePrefix(r.Dst)
		if ip, err2 := netip.ParseAddr(r.Dst); err != nil && err2 == nil {
			dst, err = ip.Prefix(ip.BitLen())
		}
		if err != nil || !slices.ContainsFunc(labNets, func(n netip.Prefix) bool { return n.Bits() <= dst.Bits() && n.Contains(dst.Addr()) }) {
			return fmt.Errorf("there's a route to %s", r.Dst)
		}
	}
	for _, path := range hostSockets {
		if answers(path) {
			return fmt.Errorf("%s answers: the host's name service could look up .local names on its network", path)
		}
	}
	return nil
}
