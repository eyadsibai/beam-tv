//go:build linux || darwin

package discover

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// beam setup <address> asks that address alone, and one behind a router too.

// look is the addresses beam-core discover <ip> finds, and what each device heard.
func (h *home) look(ip string, devices ...contract.Device) ([]string, map[string]contract.Heard) {
	h.t.Helper()
	r := h.lab.Run(h.on(), devices, h.Path("install/bin/beam-core"), "discover", ip)
	if r.Code != 0 || r.Err != "" {
		h.t.Fatalf("beam-core discover %s: exit %d, %q", ip, r.Code, r.Err)
	}
	var got []found
	if err := json.Unmarshal([]byte(r.Out), &got); err != nil {
		h.t.Fatalf("beam-core discover %s: %v: %q", ip, err, r.Out)
	}
	ips := []string{}
	for _, d := range got {
		ips = append(ips, d.IP)
	}
	return ips, r.Heard
}

func hows(searches []contract.Search) map[string]bool {
	got := map[string]bool{}
	for _, s := range searches {
		got[s.How] = true
	}
	return got
}

var far = with(bravia, func(d *contract.Device) { d.IP = "192.0.2.50" })

func TestOneAddress_BehindARouter(t *testing.T) {
	h := newHome(t, bashRuns)
	got, heard := h.look("192.0.2.50", far, bravia)
	if !slices.Equal(got, []string{"192.0.2.50"}) {
		t.Errorf("found %q", got)
	}
	if h := hows(heard["192.0.2.50"].SSDP); len(h) != 1 || !h["unicast"] {
		t.Errorf("192.0.2.50 was searched by %v", h)
	}
	if s := heard["192.0.2.9"].SSDP; len(s) > 0 {
		t.Errorf("192.0.2.9 was searched: %+v", s)
	}
}

// setUp has beam setup set the TV up, and fails unless it was set up as dlna at ip.
func (h *home) setUp(given, ip string, devices ...contract.Device) {
	h.t.Helper()
	os.Remove(h.Path("bin/cec-client")) // setup looks for a TV on HDMI-CEC too
	r := h.beam(devices, "setup", given)
	conf, _ := os.ReadFile(h.Path(config))
	if !strings.Contains(string(conf), "='dlna "+ip+"'\n") {
		h.t.Errorf("beam setup %q: exit %d, %q, %q; the config: %q", given, r.Code, r.Out, r.Err, conf)
	}
}

func TestOneAddress_SetUpBehindARouter(t *testing.T) {
	newHome(t, bashRuns).setUp("192.0.2.50", "192.0.2.50", far)
}

func TestOneAddress_OnThisNetwork(t *testing.T) {
	h := newHome(t, bashRuns)
	// By multicast too, for a TV that answers only that; what else answers it isn't asked for
	got, heard := h.look("192.0.2.9", with(bravia, func(d *contract.Device) { d.NoUnicast = true }), chromecast)
	if !slices.Equal(got, []string{"192.0.2.9"}) {
		t.Errorf("found %q", got)
	}
	asked := map[string]bool{}
	for _, q := range heard["192.0.2.14"].MDNS {
		asked[q.How] = true
	}
	if len(asked) != 1 || !asked["multicast"] {
		t.Errorf("192.0.2.14 was asked by %v", asked)
	}
}

func TestOneAddress_NobodyToAsk(t *testing.T) {
	h := newHome(t, bashRuns)
	// This computer's own, and ones no TV has (a public address is internal/shared/discover's TestAt)
	for _, ip := range []string{contract.LabOwn, "192.0.2.30", "192.0.2.255"} {
		if got, _ := h.look(ip, bravia); len(got) > 0 {
			t.Errorf("%s: found %q", ip, got)
		}
	}
}

func TestOneAddress_NotAnAddress(t *testing.T) {
	h := newHome(t, bashRuns)
	// Said at once, and nobody's asked. (A .local name is refused just the same: internal/cli's
	// TestWanted. The seal won't give one to a run.)
	for _, given := range []string{"tv.example", "192.0.2.070", "192.0.2.9 192.0.2.14"} {
		r := h.beam([]contract.Device{bravia}, "setup", given)
		r.Want(1, "", "beam: '"+given+"' isn't an address Beam can ask; give the TV's in numbers, like 192.168.1.20\n")
		if heard := r.Heard["192.0.2.9"]; len(heard.SSDP)+len(heard.MDNS) > 0 {
			t.Errorf("%q: 192.0.2.9 heard %+v", given, heard)
		}
		os.Remove(h.Path(logFile)) // which has beam's example now, an address the seal won't give a run
	}
}

func TestOneAddress_SpacesAroundIt(t *testing.T) {
	newHome(t, bashRuns).setUp(" 192.0.2.9 ", "192.0.2.9", bravia)
}
