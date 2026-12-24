//go:build linux || darwin

package mcp

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestVolumePolicyMCP(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sim := realLG(t, f, "living")
	f.ConfigTOML("default='living'\n[tv.living]\nkind='lg'\nhost='" + sim.Host() + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	c := f.launch(f.Home)
	r := c.call("volume", object{"action": "set", "level": 40})
	same(t, r["isError"], true)
	if !strings.Contains(content(t, r), "volume limit is 25 right now") {
		t.Fatalf("missing refusal: %s", content(t, r))
	}
	var state lg.State
	sim.State(&state)
	same(t, state.Volume, 12)
	c.ok("volume", object{"action": "set", "level": 25})
	sim.State(&state)
	same(t, state.Volume, 25)
}
