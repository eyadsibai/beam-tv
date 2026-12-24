package sonos

import (
	"context"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestCoordinatorLocationStaysWithinTransportBoundary(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "2130706433", "localhost"} {
		s := Speaker{info: device.Info{Host: host}, port: 1400}
		for _, location := range []string{
			"https://127.0.0.1:1400/xml/device_description.xml",
			"http://127.0.0.1:1400/unrelated",
			"http://127.0.0.1:1400/xml/device_description.xml?unrelated=true",
			"http://user@127.0.0.1:1400/xml/device_description.xml",
			"http://127.0.0.1.nonesuch:1400/xml/device_description.xml",
			"http://192.0.2.1:1400/xml/device_description.xml",
		} {
			if _, err := s.coordinatorAt(location); err == nil {
				t.Errorf("%s: accepted coordinator location %s", host, location)
			}
		}
	}
}

// The discovery scan stores only small, corroboratable group views. A large
// response cannot keep unbounded topology maps for every detected address.
func TestDiscoveryGroupBoundsMembers(t *testing.T) {
	f := newFake(t)
	var topology strings.Builder
	topology.WriteString(`<ZoneGroupState><ZoneGroups><ZoneGroup Coordinator="RINCON_1">`)
	for i := 1; i <= 129; i++ {
		fmt.Fprintf(&topology, `<ZoneGroupMember UUID="RINCON_%d" Location="http://127.0.0.%d:1400/xml/device_description.xml"/>`, i, i)
	}
	topology.WriteString(`</ZoneGroup></ZoneGroups></ZoneGroupState>`)
	f.on("GetZoneGroupState", func(w http.ResponseWriter) {
		fmt.Fprintf(w, `<Envelope><Body><GetZoneGroupStateResponse><ZoneGroupState>%s</ZoneGroupState></GetZoneGroupStateResponse></Body></Envelope>`, html.EscapeString(topology.String()))
	})
	previous := dial
	defer func() { dial = previous }()
	dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "127.0.0.1:1400" {
			t.Errorf("unexpected discovery target %s", address)
		}
		return previous(ctx, network, f.srv.Listener.Addr().String())
	}
	if leader, members := ReadGroup(t.Context(), netip.MustParseAddr("127.0.0.1"), "RINCON_1"); leader.IsValid() || len(members) != 0 {
		t.Errorf("oversized discovery group retained %d members", len(members))
	}
}
