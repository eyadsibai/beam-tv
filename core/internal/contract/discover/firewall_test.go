//go:build linux || darwin

package discover

import (
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestFirewallDiscoveryAndroidAndCastWithoutSSDP(t *testing.T) {
	h := newHome(t)
	const service = "_androidtvremote2._tcp.local"
	owner := dnsName("Bedroom." + service)
	claim := "bt=aa:bb:cc:dd:ee:ff"
	txt := append([]byte{byte(len(claim))}, claim...)
	answer := slices.Concat(
		[]byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 2},
		mdnsRecord(dnsName(service), 12, owner),
		mdnsRecord(owner, 16, txt),
		mdnsRecord(owner, 33, append([]byte{0, 0, 0, 0, 0x19, 0x42}, dnsName("other.local")...)),
	)
	android := contract.Device{IP: "192.0.2.21", AndroidMDNS: [][]byte{answer}, NoMulticast: true}
	const path = "/setup/eureka_info?params=device_info,name"
	cast := contract.Device{
		IP: "192.0.2.22", TCP: []int{8009}, HTTPPort: 8008,
		Pages: map[string]contract.Page{path: {Body: `{"name":"Office display","device_info":{"model_name":"Chromecast Ultra","ssdp_udn":"01234567-89ab-cdef-0123-456789abcdef","capabilities":{"display_supported":true}}}`}},
	}
	audioOnly := contract.Device{
		IP: "192.0.2.23", TCP: []int{8009}, HTTPPort: 8008,
		Pages: map[string]contract.Page{path: {Body: `{"name":"Speaker","device_info":{"capabilities":{"display_supported":false}}}`}},
	}
	r := h.beam([]contract.Device{android, cast, audioOnly}, "discover", "--json")
	if r.Code != 0 || r.Err != searching {
		t.Fatalf("discover: exit %d %q %q", r.Code, r.Out, r.Err)
	}
	want(t, decode(t, r.Out), []found{
		dev(android.IP, "androidtv", "Bedroom", "", "", control, noCast),
		dev(cast.IP, "chromecast", "Office display", "Google", "Chromecast Ultra", castAs("yes")),
	})
	for _, d := range []contract.Device{cast, audioOnly} {
		if !slices.Equal(r.Heard[d.IP].HTTP, []string{path}) || r.Heard[d.IP].TCP[8009] != 1 {
			t.Errorf("setup read or directed Cast port probe missing for %s", d.IP)
		}
	}
	if strings.Contains(r.Out, "aa:bb:cc:dd:ee:ff") {
		t.Fatal("an unverified MAC advertisement appeared in the public discovery JSON")
	}
}

// No unsolicited broad discovery from ordinary commands, even when discovery
// is enabled inside the sealed test network.
func TestFirewallDiscoveryNormalStatusDoesNotSweep(t *testing.T) {
	h := newHome(t)
	h.write("[tv.box]\nkind = 'dlna'\nhost = '192.0.2.9'\n")
	other := contract.Device{IP: "192.0.2.22", TCP: []int{3001, 8001, 6466, 8009}, MDNS: [][]byte{cast{}.answer()}}
	r := h.beam([]contract.Device{bravia, other}, "status")
	untouched(t, other.IP, r.Heard[other.IP], 3001, 8001, 6466, 8009)
}

func TestFirewallDiscoveryBusySearchDoesNotProbe(t *testing.T) {
	h := newHome(t)
	if err := os.MkdirAll(h.Path("state/beam"), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(h.Path("state/beam/discovery.lock"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"discover"}, {"discover", "--json"}, {"setup"}} {
		r := h.beam([]contract.Device{bravia, chromecast}, args...)
		errText := "beam: another network search is running; try again when it finishes\n"
		if args[0] == "setup" {
			r.Want(1, "searching the network for TVs and speakers...\n", errText)
		} else {
			r.Want(1, "", searching+errText)
		}
		for _, d := range []contract.Device{bravia, chromecast} {
			heard := r.Heard[d.IP]
			if len(heard.SSDP)+len(heard.MDNS)+len(heard.HTTP) != 0 {
				t.Errorf("a skipped search contacted %s", d.IP)
			}
			for _, n := range heard.TCP {
				if n != 0 {
					t.Errorf("a skipped search opened a connection to %s", d.IP)
				}
			}
		}
	}
}

// A readable, unwritable state directory must not make discovery fail.
func TestFirewallDiscoveryUnavailableLockStillSearches(t *testing.T) {
	h := newHome(t)
	state := h.Path("state/beam")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(state, 0o700) })
	r := h.beam([]contract.Device{bravia}, "discover", "--json")
	r.Want(0, asJQ(t, []found{braviaFound}), searching)
	if files, err := os.ReadDir(state); err != nil || len(files) != 0 {
		t.Errorf("discovery wrote to the unavailable state directory: %v %v", files, err)
	}
	if _, err := os.Stat(h.Path(config)); !os.IsNotExist(err) {
		t.Errorf("read-only discovery created settings: %v", err)
	}
}

func TestFirewallDiscoveryUnusableLockPathStillSearches(t *testing.T) {
	h := newHome(t)
	// A directory at the lock path always makes the lock open fail, even
	// for a test runner with permission to write elsewhere in state/beam.
	lock := h.Path("state/beam/discovery.lock")
	if err := os.MkdirAll(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	r := h.beam([]contract.Device{bravia}, "discover", "--json")
	r.Want(0, asJQ(t, []found{braviaFound}), searching)
	if info, err := os.Stat(lock); err != nil || !info.IsDir() {
		t.Errorf("discovery changed the unusable lock: %v %v", info, err)
	}
	if _, err := os.Stat(h.Path(config)); !os.IsNotExist(err) {
		t.Errorf("read-only discovery created settings: %v", err)
	}
}
