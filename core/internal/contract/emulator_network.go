//go:build linux || darwin

package contract

import (
	"strings"
	"testing"
)

// The fixed addresses from scripts/tv-emulator's isolated TEST-NET-1 network.
const (
	EmulatorComputer = "192.0.2.1"
	EmulatorDLNA     = "192.0.2.10"
	EmulatorLG       = "192.0.2.20"
	EmulatorSamsung  = "192.0.2.30"
	EmulatorRoku     = "192.0.2.40"
)

// Only EmulatorMain may activate this mode, after checking the external namespace.
var emulatorMode bool

// EmulatorMain is the external emulator suite's TestMain. Outside the launcher it
// runs only the test code (device tests skip); it never enables discovery there.
func EmulatorMain(m *testing.M) { main(m, nil, true) }

// NewEmulatorHome enables discovery in a checked external emulator namespace.
// All other scratch-home protections still apply.
func NewEmulatorHome(t testing.TB) *Home {
	t.Helper()
	if !emulatorMode {
		t.Fatal("external emulator mode is not active")
	}
	if err := CheckEmulatorNetwork(); err != nil {
		t.Fatal(err)
	}
	// The ordinary home sends web traffic to a dead proxy. Permit direct HTTP
	// only to the verified synthetic devices (including the screenshot URL).
	direct := strings.Join([]string{EmulatorComputer, EmulatorDLNA, EmulatorLG, EmulatorSamsung, EmulatorRoku}, ",")
	return New(t).With("BEAM_NO_DISCOVERY=", "NO_PROXY="+direct, "no_proxy="+direct)
}
