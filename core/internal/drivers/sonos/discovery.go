package sonos

import (
	"context"
	"net/netip"
	"net/url"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// DiscoveryGroup is a group of speakers as one of them reports it.
type DiscoveryGroup struct {
	Leader  netip.Addr
	Members map[netip.Addr]string // their ids, the leader's too
	Bonded  map[netip.Addr]bool   // the members that are part of another one's room, like a stereo pair's second
}

// ReadGroup reads the topology reported by a Sonos whose local description
// identified uid. It never follows the advertised addresses. The caller can
// compare this view with a separately discovered coordinator's own view.
func ReadGroup(ctx context.Context, ip netip.Addr, uid string) DiscoveryGroup {
	s := &Speaker{info: device.Info{Kind: "sonos", Host: ip.String()}, addr: ip.String(), port: 1400}
	groups, err := s.topology(ctx)
	if err != nil {
		return DiscoveryGroup{}
	}
	group := findGroup(groups, func(member topologyMember) bool {
		return member.UID == uid && discoveryAddress(member.Location) == ip
	})
	if group == nil || group.Coordinator == "" {
		return DiscoveryGroup{}
	}
	g := DiscoveryGroup{Members: map[netip.Addr]string{}, Bonded: map[netip.Addr]bool{}}
	for _, member := range group.Members {
		addr := discoveryAddress(member.Location)
		if addr.IsValid() && member.UID == group.Coordinator {
			g.Leader = addr
		}
		for i, m := range append([]topologyMember{member}, member.Satellites...) {
			if a := discoveryAddress(m.Location); a.IsValid() && m.UID != "" {
				// A discovery scan may receive many topology replies. Keep
				// only small views, with room for more than a home system.
				if len(m.UID) > 128 || len(g.Members) >= 128 && g.Members[a] == "" {
					return DiscoveryGroup{}
				}
				if previous := g.Members[a]; previous != "" && previous != m.UID {
					return DiscoveryGroup{}
				}
				g.Members[a] = m.UID
				if i > 0 || m.Invisible == "1" {
					g.Bonded[a] = true
				}
			}
		}
	}
	if !g.Leader.IsValid() || g.Members[ip] != uid {
		return DiscoveryGroup{}
	}
	return g
}

func discoveryAddress(location string) netip.Addr {
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Port() != "1400" || u.Path != "/xml/device_description.xml" || u.RawQuery != "" || u.Fragment != "" {
		return netip.Addr{}
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.Is4() || ip.IsUnspecified() || ip.IsMulticast() {
		return netip.Addr{}
	}
	return ip
}
