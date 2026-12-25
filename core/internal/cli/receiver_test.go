package cli

import (
	"context"
	"fmt"
	"github.com/eyadsibai/rimokon/core/internal/device"
	"io"
	"net/netip"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/sim/denonavr"
)

func TestReceiverPowerRespectsAddressOverride(t *testing.T) {
	sim, err := denonavr.Start(denonavr.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sim.Close)
	for _, tc := range []struct{ kind, host, variable, override string }{
		{"cec", "/dev/cec0", "CECTV_ADAPTER", "/dev/cec1"},
		{"lg", "127.0.0.5", "LGTV_HOST", "127.0.0.6"},
		{"", "127.0.0.5", "LGTV_HOST", "127.0.0.6"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			sandbox(t, fmt.Sprintf("[tv.den]\nkind = '%s'\nhost = '%s'\nspeaker = 'avr'\nspeaker_power = true\nspeaker_input = 'TV'\n[speaker.avr]\nkind = 'denon-avr'\nhost = '%s'\nport = %d\n", tc.kind, tc.host, sim.Host(), sim.Port()))
			t.Setenv(tc.variable, tc.override)
			settings, err := config.Settings()
			if err != nil {
				t.Fatal(err)
			}
			_, tvs := config.TVs(settings)
			b := &beam{settings: settings, stdout: io.Discard, stderr: io.Discard}
			cmd := &command{beam: b}
			before := len(sim.State().Calls)
			if code := cmd.linkedReceiverPower(context.Background(), tvs["den"], true); code != 0 || len(sim.State().Calls) != before {
				t.Fatalf("TV override was accompanied by selected TV's receiver requests: %d, %v", code, sim.State().Calls)
			}
		})
	}
}

func TestExplicitReceiverProbeDoesNotMistakeItForAGenericDLNATV(t *testing.T) {
	addr := netip.MustParseAddr("127.0.0.5")
	old := probeReceiver
	t.Cleanup(func() { probeReceiver = old })
	calls := 0
	probeReceiver = func(_ context.Context, got netip.Addr, profile device.SpeakerKind) bool {
		calls++
		return got == addr && profile.Port == 23
	}
	for _, tc := range []struct {
		kind string
		want bool
	}{{"", true}, {"dlna", true}, {"heos", false}, {"lg", false}} {
		var devices []discover.Device
		if tc.kind != "" {
			devices = []discover.Device{{IP: addr.String(), Kind: tc.kind}}
		}
		before := calls
		got, ok := explicitReceiver(context.Background(), addr, devices)
		if ok != tc.want || (calls != before) != tc.want || ok && (got.Kind != "denon-avr" || got.IP != addr.String()) {
			t.Errorf("kind %q: receiver %+v, accepted %t, probe calls %d", tc.kind, got, ok, calls-before)
		}
	}
	before := calls
	if _, ok := explicitReceiver(context.Background(), netip.MustParseAddr("192.0.2.1"), nil); ok || calls != before {
		t.Fatal("forbidden discovery address reached receiver probe")
	}
}
