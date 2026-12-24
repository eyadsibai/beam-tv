package drivers

import (
	"errors"
	"slices"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// What a kind registers of itself is what its driver does: each yes or no is held against the
// interface, or the setting, that it speaks for.
func TestWhatAKindSaysOfItself(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, v := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(v, t.TempDir())
	}
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	for _, kind := range config.OwnKinds {
		t.Setenv(config.AddressVariable(kind), "") // the guard's address
		about := device.About(kind)
		drv := about.New(device.Config{Name: "box", Kind: kind, Host: "127.0.0.9"})

		_, wakes := drv.(device.Waker) // the TV over HDMI-CEC is woken by the cable
		if about.WakeOnLAN != (wakes && !about.NoNetwork) {
			t.Errorf("%s: WakeOnLAN %t, and it wakes: %t", kind, about.WakeOnLAN, wakes)
		}
		_, says := drv.(device.StandbyTeller)
		if (about.InfoPort != 0) != says || says && !slices.Contains(about.Ports[1:], about.InfoPort) {
			t.Errorf("%s: InfoPort %d of %v, and it says when it's in standby: %t", kind, about.InfoPort, about.Ports, says)
		}
		if err := config.AddTV("box", kind, "/dev/ttyACM0"); (err == nil) != about.NoNetwork {
			t.Errorf("%s: NoNetwork %t, and an adapter for its host: %v", kind, about.NoNetwork, err)
		}
		// One that's looked for says that it wasn't found, and not that no TV is set up
		if l, ok := about.New(device.Config{Name: "box", Kind: kind}).(device.Locator); ok {
			if host, err := l.Host(t.Context()); about.Searched != errors.Is(err, device.ErrUnreachable) {
				t.Errorf("%s: Searched %t, and with no address: %q, %v", kind, about.Searched, host, err)
			}
		} else if about.Searched {
			t.Errorf("%s: Searched, and it can't say where it is", kind)
		}
		if about.NoNetwork && (about.Searched || len(about.Ports) > 0 || about.Cast != device.ByDLNA || about.LatePlayer) {
			t.Errorf("%s has no network, and %+v", kind, about)
		}
		for _, field := range about.PortFields {
			if len(about.Ports) == 0 {
				t.Errorf("%s: %s changes a port it hasn't", kind, field)
			}
		}
	}
}
