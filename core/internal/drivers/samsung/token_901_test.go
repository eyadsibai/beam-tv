package samsung

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
)

const cableMAC = "02:00:00:00:00:33"

// The TV's token doesn't go to what takes the remote's connection but doesn't say which TV it is, when the
// neighbour table has another MAC address there (#901). It may be the TV on a cable, saved with its Wi-Fi
// address, that's still starting: so it isn't called another device.
func TestTheTokenIsntShownToWhatDoesntSay(t *testing.T) {
	for name, tc := range map[string]struct {
		neighbour string
		info      string // what 8001 says; "shut": nothing takes connections there
		remote    bool   // whether 8002 is open
		tokens    int
		want      error
	}{
		"another device, 8001 shut":             {otherMAC, "shut", true, 0, device.ErrNoAnswer},
		"another device, 8001 says nothing":     {otherMAC, "text", true, 0, device.ErrNoAnswer},
		"the TV, 8001 shut":                     {tvMAC, "shut", true, 1, nil},
		"the TV, 8001 says nothing":             {tvMAC, "text", true, 1, nil},
		"not in the neighbour table, 8001 shut": {"", "shut", true, 1, nil},
		"no address in the table, 8001 shut":    {"00:00:00:00:00:00", "shut", true, 1, nil},
		"the TV on a cable, and on":             {cableMAC, "", true, 1, nil},
		"the TV on a cable, off":                {cableMAC, "shut", false, 0, device.ErrUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			before := savedAt("127.0.0.1", tvMAC)
			fresh(t, before)
			lan(t, "", map[string]string{"127.0.0.1": tc.neighbour})
			tv := newFakeTV(t)
			token(t, "12345678")
			tv.tokens["12345678"] = true
			d := tv.at("127.0.0.1", tvMAC)
			if tc.info == "shut" {
				d.infoPort = "1"
			} else {
				tv.info = tc.info
			}
			if !tc.remote {
				d.tlsPort = "1"
			}
			err := connect(t, d).Key(context.Background(), "home")
			if !errors.Is(err, tc.want) || errors.Is(err, follow.ErrAnother) {
				t.Errorf("%v", err)
			}
			if errors.Is(err, device.ErrNoAnswer) && (!strings.Contains(err.Error(), "doesn't say which TV it is") || strings.Contains(err.Error(), "127.0.0.1")) {
				t.Errorf("it says %q", err)
			}
			if len(tv.shown) != tc.tokens || conf(t) != before {
				t.Errorf("%d tokens shown, the config %q", len(tv.shown), conf(t))
			}
		})
	}
}

// Once such a TV has started and says which it is, the same program's next key gets through. What needs no
// token went to it before too.
func TestATVOnACableThatStarts(t *testing.T) {
	fresh(t, savedAt("127.0.0.1", tvMAC))
	lan(t, "", map[string]string{"127.0.0.1": cableMAC})
	tv := newFakeTV(t)
	token(t, "12345678")
	tv.tokens["12345678"] = true
	d := tv.at("127.0.0.1", tvMAC)
	up := d.infoPort
	d.infoPort = "1"
	s, ctx := connect(t, d), context.Background()
	if err := s.Key(ctx, "home"); !errors.Is(err, device.ErrNoAnswer) {
		t.Errorf("while it starts: %v", err)
	}
	if _, err := s.Volume(ctx); err != nil {
		t.Errorf("its volume: %v", err)
	}
	d.infoPort = up
	if err := s.Key(ctx, "home"); err != nil || len(tv.shown) != 1 {
		t.Errorf("once it's on: %v, %d tokens shown", err, len(tv.shown))
	}
}
