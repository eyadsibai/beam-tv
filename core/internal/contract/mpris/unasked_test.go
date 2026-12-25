//go:build linux

package mpris

import (
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// It looks at the TV by itself, so the TV isn't to ask whether to pair.
func TestTV_ItDoesntPair(t *testing.T) {
	d := newDesk(t, func(s *settings) { s.kind = "lg" })
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), Pairing: "deny"})
	})
	d.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '" + sim.Host() + "'\n")
	d.start()
	time.Sleep(3 * time.Second) // it asks for the status as it starts
	if n := sim.Simulator.(*lg.Sim).State().Prompts; n != 0 {
		t.Errorf("the TV asked %d times", n)
	}
}
