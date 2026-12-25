//go:build linux || darwin

package setup

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// Two LG TVs, den saved with its MAC address and no host, and the other is the one that answers
// to the name every LG TV has (#834). In the lab, whose addresses the search may ask about.
func TestLG_SavedWithOnlyItsMAC(t *testing.T) {
	const (
		denIP  = "192.0.2.9"
		prompt = "Accept the pairing prompt on the TV...\n"
		conf   = "default = 'den'\n[tv.den]\nkind = 'lg'\nmac = '" + lg.DefaultMAC + "'\n"
	)
	h := newHome(t)
	h.write(conf)
	home := h.With("BEAM_NO_DISCOVERY=", "BEAM_TEST_NO_WOL=1")
	beam := func(args ...string) *contract.LabResult {
		return h.lab.Beam(home, []contract.Device{tv("lg", denIP), tv("lg", lgIP)}, args...)
	}
	named := func(ip string) { h.Stub("avahi-resolve", `printf '%s\t`+ip+`\n' "$3"`) }
	table := func(macs string) { h.Stub("ip", `[ "$1 $2" = "neigh show" ] || exit 1; case "$3" in `+macs+` esac`) }
	h.Stub("arp", "exit 1")
	named(lgIP)
	table(denIP + `) echo "$3 dev lan0 lladdr ` + lg.DefaultMAC + ` REACHABLE" ;; ` + lgIP + `) echo "$3 dev lan0 lladdr 02:00:00:00:00:99 REACHABLE" ;;`)
	refused := "lgtv: an LG TV answers at " + lgIP + ", but its MAC address isn't den's; if it is den, set tv.den.host in " + h.Path(config) + "\n"
	want(t, beam("vol", "30"), 1, "", refused)
	want(t, beam("tv", "host"), 1, "", refused)
	if got, keys := h.conf(), h.keyFiles(); got != conf || len(keys) > 0 {
		t.Errorf("the config is %q, the keys %q", got, keys)
	}
	// It's woken by its MAC address, whoever answers
	if r := beam("on"); r.Code != 0 || !strings.HasPrefix(r.Out, "wake packet sent ") || r.Err != "" {
		t.Errorf("on: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	// The TV itself is taken, and its address saved
	named(denIP)
	want(t, beam("vol", "30"), 0, "", prompt)
	if got := h.conf(); !strings.Contains(got, "host = '"+denIP+"'") {
		t.Errorf("the config is %q", got)
	}
}

// One whose MAC address isn't known is taken, as ever.
func TestLG_SavedWithOnlyItsMACAndTheOnesFoundUnknown(t *testing.T) {
	h := newHome(t)
	h.write("default = 'den'\n[tv.den]\nkind = 'lg'\nmac = '" + lg.DefaultMAC + "'\n")
	h.Stub("avahi-resolve", `printf '%s\t`+lgIP+`\n' "$3"`)
	h.Stub("ip", "exit 0")
	h.Stub("arp", "exit 1")
	want(t, h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{tv("lg", lgIP)}, "vol", "30"), 0, "", "Accept the pairing prompt on the TV...\n")
}
