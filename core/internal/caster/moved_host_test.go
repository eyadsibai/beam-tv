package caster

import (
	"context"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// movedTV is a TV that its driver found at another address than the one saved.
type movedTV struct{ device.Driver }

func (movedTV) Host(context.Context) (string, error) { return "192.0.2.8", nil }

// Casting goes where the driver says that the TV is.
func TestTheHostOfATVThatMoved(t *testing.T) {
	device.Register("moved187", device.Kind{Cast: device.ByGoogleCast, New: func(device.Config) device.Driver { return movedTV{} }})
	h := newHome(t)
	for name, value := range map[string]string{"HOME": h.dir, "XDG_CONFIG_HOME": h.path("config"), "XDG_STATE_HOME": h.path("state"),
		"BEAM_NO_DISCOVERY": "1", "BEAM_TV": "", config.CastAddressVariable: ""} {
		t.Setenv(name, value)
	}
	h.write("config/beam/config.toml", "[tv.living]\nkind = 'moved187'\nhost = '192.0.2.7'\n", 0o600)
	if host, err := tvHost(t.Context(), "living"); host != "192.0.2.8" || err != nil {
		t.Errorf("%q, %v", host, err)
	}
}
