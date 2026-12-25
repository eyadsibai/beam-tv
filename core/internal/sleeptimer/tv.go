package sleeptimer

import (
	"cmp"
	"net/netip"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// TV is what tells one TV from another that has its name later: the kind, and the MAC address or,
// without one, the address.
type TV struct {
	Kind string `json:"kind"`
	Host string `json:"host,omitempty"` // an address, a .local name or an HDMI-CEC adapter
	MAC  string `json:"mac,omitempty"`  // 12 hex digits
}

// TVOf is the TV of a line in the settings.
func TVOf(tv *config.Dict) TV {
	is := TV{Kind: cmp.Or(tv.Value("kind"), config.DefaultKind), Host: tv.Value("host"), MAC: config.NormMAC(tv.Value("mac"))}
	if is.Kind == "cec" { // what it's plugged into: the adapter, and which device on it
		if is.Host == "" {
			is.Host = "auto"
		}
		if addr := tv.Value("addr"); addr != "" {
			is.Host += " addr=" + addr
		}
		return is
	}
	if a, err := netip.ParseAddr(is.Host); err == nil {
		is.Host = a.Unmap().String()
	} else { // the name of a computer, in any case: Living.local.
		is.Host = strings.TrimSuffix(strings.ToLower(is.Host), ".")
	}
	return is
}

// Same says whether now is the TV that was. Its MAC address says so, whatever its address is now;
// when Beam doesn't know it for both, they need the same address. Names aren't looked up: a
// .local name is the same when it's written the same.
func (was TV) Same(now TV) bool {
	if was.Kind != now.Kind {
		return false
	}
	if was.MAC != "" && now.MAC != "" {
		return was.MAC == now.MAC
	}
	return was.Host == now.Host
}
