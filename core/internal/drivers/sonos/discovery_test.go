package sonos

import (
	"context"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/netip"
	"testing"
)

// A stereo pair's second speaker and a home cinema's are part of a room, not rooms: Sonos marks the
// first Invisible in the group, and lists the others inside the member they belong to. This isn't
// recorded from a speaker: it's written after how SoCo reads both.
func TestDiscoveryGroupTellsBondedSpeakers(t *testing.T) {
	f := newFake(t)
	at := func(last int) string {
		return fmt.Sprintf(`UUID="RINCON_%d" Location="http://127.0.0.%d:1400/xml/device_description.xml"`, last, last)
	}
	topology := `<ZoneGroupState><ZoneGroups><ZoneGroup Coordinator="RINCON_1" ID="RINCON_1:7">` +
		`<ZoneGroupMember ` + at(1) + ` ZoneName="Living Room" HTSatChanMapSet="RINCON_1:LF,RF;RINCON_4:SW;RINCON_5:LR">` +
		`<Satellite ` + at(4) + ` ZoneName="Living Room" Invisible="1"/>` +
		`<Satellite ` + at(5) + ` ZoneName="Living Room"/></ZoneGroupMember>` +
		`<ZoneGroupMember ` + at(2) + ` ZoneName="Kitchen" ChannelMapSet="RINCON_2:LF,LF;RINCON_3:RF,RF" Invisible="0"/>` +
		`<ZoneGroupMember ` + at(3) + ` ZoneName="Kitchen" ChannelMapSet="RINCON_2:LF,LF;RINCON_3:RF,RF" Invisible="1"/>` +
		`</ZoneGroup></ZoneGroups></ZoneGroupState>`
	f.on("GetZoneGroupState", func(w http.ResponseWriter) {
		fmt.Fprintf(w, `<Envelope><Body><GetZoneGroupStateResponse><ZoneGroupState>%s</ZoneGroupState></GetZoneGroupStateResponse></Body></Envelope>`, html.EscapeString(topology))
	})
	previous := dial
	defer func() { dial = previous }()
	dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return previous(ctx, network, f.srv.Listener.Addr().String())
	}
	g := ReadGroup(t.Context(), netip.MustParseAddr("127.0.0.1"), "RINCON_1")
	if g.Leader != netip.MustParseAddr("127.0.0.1") || len(g.Members) != 5 {
		t.Fatalf("%+v", g)
	}
	for last, bonded := range map[byte]bool{1: false, 2: false, 3: true, 4: true, 5: true} {
		if got := g.Bonded[netip.AddrFrom4([4]byte{127, 0, 0, last})]; got != bonded {
			t.Errorf("speaker %d: part of another room's %v, want %v", last, got, bonded)
		}
	}
}
