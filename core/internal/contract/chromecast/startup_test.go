//go:build linux || darwin

package chromecast

import (
	"slices"
	"testing"
)

func TestSimulatorStartsOnNumericLoopback(t *testing.T) {
	h := newCast(t)
	h.Beam("status").Want(0, textStatus(deviceName, "idle", "30"), "")
	if asked := h.state().Eureka; len(asked) == 0 || slices.ContainsFunc(asked, func(r eurekaRequest) bool { return r.Port != 8443 }) {
		t.Fatalf("Eureka requests %v; want HTTPS without falling back to HTTP", asked)
	}

	// Both HTTP servers and the Cast TLS listener still work, including the
	// HTTP fallback, and the simulator accepts state changes.
	h.reset()
	h.sim.Set(map[string]any{"no_https_eureka": true})
	h.Beam("status").Want(0, textStatus(deviceName, "idle", "30"), "")
	if asked := h.state().Eureka; len(asked) < 2 || asked[0].Port != 8443 || asked[1].Port != 8008 {
		t.Errorf("Eureka requests %v; want HTTPS then HTTP", asked)
	}
}
