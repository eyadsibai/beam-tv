//go:build linux || darwin

package setup

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// Setup says why pairing failed in the words rimokon pair has, before its own last line (#758).
func TestSetupSaysWhyPairingFailed(t *testing.T) {
	const refused = "The TV refused this computer.\n"
	for _, tc := range []struct {
		name, kind, ip string
		state          string // the simulator's
		says           string
	}{
		{"LG, No", "lg", lgIP, "deny", "lgtv: pairing refused: 403 User denied access\n" + refused + "Try: run it again and choose Yes on the TV.\n"},
		{"LG, its port refuses", "lg", lgIP, "shut", "The TV's address answers, but refuses the remote's port.\n" +
			"Likely: LG Connect Apps (or Mobile TV On) is off, or the TV is in standby.\nTry: turn the TV on, then check that setting under Network.\n"},
		{"Samsung, No", "samsung", "192.0.2.11", "deny", refused + "Try: remove Beam from the TV's Settings > "},
		{"Samsung, nobody answered", "samsung", "192.0.2.11", "timeout", "Nobody answered the prompt on the TV.\nTry: accept the prompt on the TV. "},
		{"Samsung, its port refuses", "samsung", "192.0.2.11", "shut", "The TV's address answers, but refuses the remote's port.\nLikely: the TV is still starting.\n"},
		{"Android TV, its port refuses", "androidtv", atvIP, "shut", "The TV's address answers, but refuses the port to pair at.\n" +
			"Likely: the TV is in standby or still starting.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			h.Stub("avahi-resolve", "exit 1") // LG is asked for by name too when its port refuses: mDNS finds none
			r := h.setup([]contract.Device{tv(tc.kind, tc.ip, tc.state)}, nil, tc.ip)
			if r.Code != 1 || strings.Count(r.Err, tc.says) != 1 || strings.Count(r.Err, "\nTry: ") != 1 ||
				!strings.HasSuffix(r.Err, "; run rimokon setup again\n") {
				t.Errorf("exit %d, stderr %q", r.Code, r.Err)
			}
			if h.hasConfig() {
				t.Errorf("the config is %q", h.conf())
			}
		})
	}
}

const throughVPN = "Traffic to this TV goes through wg0, not eth7.\nLikely: the VPN is in the way.\nTry: turn off the VPN on wg0 and run it again.\n"

// A VPN on the way to the TV is named only when nothing at the TV's address answers: some reach
// their TV through one on purpose (#758).
func TestSetupNamesTheVPNOnlyWhenTheTVIsSilent(t *testing.T) {
	for _, tc := range []struct {
		name, ip, state string // the simulator's, "" for no TV there
		named           bool
	}{{"nothing there", "192.0.2.5", "", true}, {"it refuses every port", "192.0.2.30", "", false}, {"it said No", lgIP, "deny", false}, {"its port refuses", lgIP, "shut", false}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			h.Stub("avahi-resolve", "exit 1")
			h.throughWG0()
			var devices []contract.Device
			if tc.state != "" {
				devices = append(devices, tv("lg", tc.ip, tc.state))
			}
			r := h.setup(devices, nil, tc.ip)
			if r.Code != 1 || strings.Contains(r.Err, throughVPN) != tc.named || strings.Contains(r.Err, "wg0") != tc.named {
				t.Errorf("exit %d, stderr %q", r.Code, r.Err)
			}
		})
	}
}

// rimokon pair names it too: for the TV that's set up, and for one at an address.
func TestPairNamesTheVPNWhenTheTVIsSilent(t *testing.T) {
	for kind, args := range map[string][]string{"lg": {"pair"}, "androidtv": {"pair", "192.0.2.5"}} {
		t.Run(kind, func(t *testing.T) {
			h := newHome(t)
			h.Stub("avahi-resolve", "exit 1")
			h.throughWG0()
			at := "192.0.2.5"
			if len(args) > 1 {
				at = "192.0.2.30" // which isn't silent
			}
			h.write("default = 'den'\n[tv.den]\nkind = '" + kind + "'\nhost = '" + at + "'\n")
			if r := h.lab.Beam(h.Home, nil, args...); r.Code != 1 || !strings.HasSuffix(r.Err, throughVPN) {
				t.Errorf("exit %d, stderr %q", r.Code, r.Err)
			}
		})
	}
}

// throughWG0 has this computer in the TVs' network, and what's sent there leave through wg0.
func (h *home) throughWG0() {
	h.Stub("ip", `case "$*" in
"-j addr show") echo '[{"ifname":"eth7","operstate":"UP","addr_info":[{"family":"inet","local":"192.0.2.77","prefixlen":24}]}]' ;;
"-j route get "*) echo '[{"dev":"wg0"}]' ;;
*) exit 1 ;;
esac`)
}
