//go:build linux || darwin

package contract

import (
	"net/http"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
)

// The one way to every simulator, with the Android TV's: each test's own, changed and asked
// over its control port.
func TestSim(t *testing.T) {
	t.Parallel()
	start := func() (Simulator, error) { return atvremote.Start(atvremote.Options{Host: "127.0.0.1"}) }
	one, two := NewSim(t, start), NewSim(t, start)
	one.Set(map[string]any{"power": "standby", "volume": 7})
	var state atvremote.State
	one.State(&state)
	if state.Power != "standby" || state.Volume == nil || *state.Volume != 7 {
		t.Errorf("after Set it's %+v", state)
	}
	var other struct{ Power string }
	if two.State(&other); other.Power != "on" {
		t.Errorf("another test's simulator is %q", other.Power)
	}
	one.t = &recorder{TB: t}
	done := make(chan struct{})
	go func() { defer close(done); one.Set(map[string]any{"power": 3}) }()
	<-done
	if said := one.t.(*recorder).end(); !strings.Contains(said, "400") {
		t.Errorf("a bad value said %q", said)
	}
}

// A simulator may be at any loopback address, which a NO_PROXY of 127.0.0.1 doesn't cover.
func TestASimulatorIsNeverAskedThroughAProxy(t *testing.T) {
	if direct.Transport.(*http.Transport).Proxy != nil {
		t.Error("it's asked through the proxy the environment names")
	}
}
