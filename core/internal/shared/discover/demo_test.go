package discover

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

func TestDemoCannotEnableDiscovery(t *testing.T) {
	if os.Getenv("BEAM_DISCOVER_DEMO_TEST") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDemoCannotEnableDiscovery$")
		cmd.Env = append(os.Environ(), "BEAM_DISCOVER_DEMO_TEST=1", "BEAM_NO_DISCOVERY=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("demo child: %v\n%s", err, out)
		}
		return
	}
	p, err := demomode.NewPolicy(demomode.Endpoints{
		LGSSAP: netip.MustParseAddrPort("127.0.0.1:3000"), LGTLS: netip.MustParseAddrPort("127.0.0.1:3001"),
		LGDIAL: netip.MustParseAddrPort("127.0.0.1:36866"), LGControl: netip.MustParseAddrPort("127.0.0.1:1817"), Speaker: netip.MustParseAddrPort("127.0.0.1:1400"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	stub(t, "avahi-resolve", "echo 'test.local 127.0.0.2'\n")
	stub(t, "ip", "echo '127.0.0.2 dev lo lladdr aa:bb:cc:dd:ee:ff REACHABLE'\n")
	if !Off() || Allowed("127.0.0.1") || Allowed("192.0.2.1") {
		t.Error("demo did not suppress discovery and broadcasts")
	}
	if got := MDNS("test.local"); got != "" {
		t.Error("demo resolved a device name")
	}
	if got := MAC("127.0.0.2"); got != "" {
		t.Error("demo read the neighbor table")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := send(t.Context(), conn, []byte("probe"), netip.MustParseAddrPort("239.255.255.250:1900"), time.Now()); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("demo did not refuse SSDP multicast before sending: %v", err)
	}
}
