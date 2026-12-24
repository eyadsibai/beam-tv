//go:build linux || darwin

package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// An AI app's calls never have the TV ask whether to pair: they say what to run instead.
func TestCallsDontPair(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), Pairing: "deny"})
	})
	f.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '" + sim.Host() + "'\n")
	f.Stub("tv-screen", "exit 1")
	c := f.launch(f.Home)
	c.call("status", nil)
	said := content(t, c.call("volume", object{"action": "up"}))
	time.Sleep(200 * time.Millisecond)
	var s lg.State
	sim.State(&s)
	if s.Prompts != 0 || !strings.Contains(said, "run: rimokon pair") {
		t.Errorf("the TV asked %d times, and it says %q", s.Prompts, said)
	}
}
