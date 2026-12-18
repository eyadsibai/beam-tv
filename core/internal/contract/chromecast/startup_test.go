//go:build linux || darwin

package chromecast

import (
	"slices"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

func TestSimulatorStartsWithoutHostnameLookup(t *testing.T) {
	// Run the simulator with its usual arguments, but fail any hostname lookup
	// through socket.getfqdn. A numeric loopback bind must not depend on DNS.
	const python = `
import runpy
import socket
import sys

def unexpected_lookup(*args, **kwargs):
    raise AssertionError("Cast simulator tried to resolve a hostname")

socket.getfqdn = unexpected_lookup
sys.argv = sys.argv[1:]
runpy.run_path(sys.argv[0], run_name="__main__")
`
	h := newCastWithPython(t, "exec python3 -B -c "+py.ShellQuote(python))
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
