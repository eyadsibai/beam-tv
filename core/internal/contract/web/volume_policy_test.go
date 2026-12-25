//go:build linux || darwin

package web

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestVolumePolicyWeb(t *testing.T) {
	w := newRemote(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	w.ConfigTOML("default='living'\n[tv.living]\nkind='lg'\nhost='" + sim.Host() + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	// Pair in this scratch home before the browser sends commands.
	w.Beam("vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	sim.Set(map[string]any{"volume": 25})
	w.start(startWeb{})
	w.refused("volume", object{"step": "5dB"})
	r := w.api("volume", object{"step": "up"})
	equals(t, r["ok"], false)
	if !strings.Contains(r["error"].(string), "volume limit is 25 right now") {
		t.Fatalf("missing refusal: %v", r)
	}
	var state lg.State
	sim.State(&state)
	equals(t, state.Volume, 25)
	w.accepted("volume", object{"step": "down"})
	sim.State(&state)
	equals(t, state.Volume, 24)
}
