package sonos

import (
	"context"
	"net/netip"
	"net/url"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// ReadGroup reads the topology reported by a Sonos whose local description
// identified uid. It never follows the advertised addresses. The caller can
// compare this view with a separately discovered coordinator's own view.
func ReadGroup(ctx context.Context, ip netip.Addr, uid string) (netip.Addr, map[netip.Addr]string) {
	s := &Speaker{info: device.Info{Kind: "sonos", Host: ip.String()}, addr: ip.String(), port: 1400}
	groups, err := s.topology(ctx)
	if err != nil {
		return netip.Addr{}, nil
	}
	group := findGroup(groups, func(member topologyMember) bool {
		return member.UID == uid && discoveryAddress(member.Location) == ip
	})
	if group == nil || group.Coordinator == "" {
		return netip.Addr{}, nil
	}
	members := map[netip.Addr]string{}
	var leader netip.Addr
	for _, member := range group.Members {
		addr := discoveryAddress(member.Location)
		if addr.IsValid() && member.UID == group.Coordinator {
			leader = addr
		}
		for _, m := range append([]topologyMember{member}, member.Satellites...) {
			if a := discoveryAddress(m.Location); a.IsValid() && m.UID != "" {
				// A discovery scan may receive many topology replies. Keep
				// only small views, with room for more than a home system.
				if len(m.UID) > 128 || len(members) >= 128 && members[a] == "" {
					return netip.Addr{}, nil
				}
				if previous := members[a]; previous != "" && previous != m.UID {
					return netip.Addr{}, nil
				}
				members[a] = m.UID
			}
		}
	}
	if !leader.IsValid() || members[ip] != uid {
		return netip.Addr{}, nil
	}
	return leader, members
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
