package discover

import (
	"net"
	"net/netip"
)

// Android is a remote-service advertisement, not authenticated device identity.
type Android struct {
	Name          string
	AdvertisedMAC string
}

// Androids collects _androidtvremote2 services by the packet's actual sender.
// A service's SRV target or address records cannot move this claim elsewhere.
func Androids(answers []Answer) map[netip.Addr]Android {
	out := map[netip.Addr]Android{}
	for _, answer := range answers {
		for _, s := range answer.Services {
			if s.Type != AndroidTVService || s.Port != androidPort {
				continue
			}
			if prior, ok := out[answer.From]; ok && prior.AdvertisedMAC != "" {
				continue
			}
			tv := Android{Name: short(Clean(s.Name))}
			if mac, err := net.ParseMAC(s.TXT["bt"]); err == nil && len(mac) == 6 && mac[0]&1 == 0 {
				var nonzero byte
				for _, b := range mac {
					nonzero |= b
				}
				if nonzero != 0 {
					tv.AdvertisedMAC = mac.String()
				}
			}
			out[answer.From] = tv
		}
	}
	return out
}
