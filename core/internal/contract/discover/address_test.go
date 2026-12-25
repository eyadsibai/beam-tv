//go:build linux || darwin

package discover

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// beam setup <address> asks that address alone, and one behind a router too.

func hows(searches []contract.Search) map[string]bool {
	got := map[string]bool{}
	for _, s := range searches {
		got[s.How] = true
	}
	return got
}

var far = with(bravia, func(d *contract.Device) { d.IP = "192.0.2.50" })

func TestOneAddress_BehindARouter(t *testing.T) {
	h := newHome(t)
	heard := h.setUp("192.0.2.50", "192.0.2.50", far, bravia).Heard
	if h := hows(heard["192.0.2.50"].SSDP); len(h) != 1 || !h["unicast"] {
		t.Errorf("192.0.2.50 was searched by %v", h)
	}
	if s := heard["192.0.2.9"].SSDP; len(s) > 0 {
		t.Errorf("192.0.2.9 was searched: %+v", s)
	}
}

// setUp has beam setup set the TV up, and fails unless it was set up as dlna at ip.
func (h *home) setUp(given, ip string, devices ...contract.Device) *contract.LabResult {
	h.t.Helper()
	os.Remove(h.Path("bin/cec-client")) // setup looks for a TV on HDMI-CEC too
	r := h.beam(devices, "setup", given)
	conf, _ := os.ReadFile(h.Path(config))
	// The single-address discovery used to return exactly that one device, even
	// when other devices answered. Its public entry point now saves the result.
	var tvs int
	for _, line := range strings.Split(string(conf), "\n") {
		if strings.HasPrefix(line, "[tv.") {
			tvs++
		}
	}
	if r.Code != 0 || tvs != 1 || !strings.Contains(string(conf), "kind = 'dlna'\nhost = '"+ip+"'\n") {
		h.t.Errorf("beam setup %q: exit %d, %q, %q; the config: %q", given, r.Code, r.Out, r.Err, conf)
	}
	return r
}

func TestOneAddress_SetUpBehindARouter(t *testing.T) {
	newHome(t).setUp("192.0.2.50", "192.0.2.50", far)
}

func TestOneAddress_OnThisNetwork(t *testing.T) {
	h := newHome(t)
	// By multicast too, for a TV that answers only that; what else answers it isn't asked for
	heard := h.setUp("192.0.2.9", "192.0.2.9", with(bravia, func(d *contract.Device) { d.NoUnicast = true }), chromecast).Heard
	asked := map[string]bool{}
	for _, q := range heard["192.0.2.14"].MDNS {
		asked[q.How] = true
	}
	if len(asked) != 1 || !asked["multicast"] {
		t.Errorf("192.0.2.14 was asked by %v", asked)
	}
}

func TestOneAddress_NobodyToAsk(t *testing.T) {
	h := newHome(t)
	// Setup also lists local HDMI-CEC adapters; these fixtures have none.
	if err := os.Remove(h.Path("bin/cec-client")); err != nil {
		t.Fatal(err)
	}
	// This computer's own, and ones no TV has (a public address is internal/shared/discover's TestAt)
	for _, ip := range []string{contract.LabOwn, "192.0.2.30", "192.0.2.255"} {
		r := h.beam([]contract.Device{bravia}, "setup", ip)
		if r.Code != 1 || !strings.Contains(r.Err, ip+" didn't answer as a TV or speaker") {
			t.Errorf("setup %s: exit %d, %q, %q", ip, r.Code, r.Out, r.Err)
		}
		if _, err := os.Stat(h.Path(config)); !os.IsNotExist(err) {
			t.Errorf("setup %s wrote a config: %v", ip, err)
		}
	}
}

func TestOneAddress_NotAnAddress(t *testing.T) {
	h := newHome(t)
	// Said at once, and nobody's asked. (A .local name is refused just the same: internal/cli's
	// TestWanted. The seal won't give one to a run.)
	for _, given := range []string{"tv.example", "192.0.2.070", "192.0.2.9 192.0.2.14"} {
		r := h.beam([]contract.Device{bravia}, "setup", given)
		r.Want(1, "", "beam: '"+given+"' isn't an address Rimokon can ask; give the TV's in numbers, like 192.168.1.20\n")
		if heard := r.Heard["192.0.2.9"]; len(heard.SSDP)+len(heard.MDNS) > 0 {
			t.Errorf("%q: 192.0.2.9 heard %+v", given, heard)
		}
		os.Remove(h.Path(logFile)) // which has beam's example now, an address the seal won't give a run
	}
}

func TestOneAddress_SpacesAroundIt(t *testing.T) {
	newHome(t).setUp(" 192.0.2.9 ", "192.0.2.9", bravia)
}
