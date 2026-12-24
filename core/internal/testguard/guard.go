// Package testguard sets the default discovery boundary for native test suites.
package testguard

import (
	"os"
	"testing"
)

// Enable keeps any test-spawned Beam executable from discovering or waking a
// real device. Explicitly sealed tests can opt into discovery in their own
// subprocess environment.
func Enable() {
	if err := os.Setenv("BEAM_NO_DISCOVERY", "1"); err != nil {
		panic(err)
	}
	os.Unsetenv("RIMOKON_NO_DISCOVERY") // it would win
}

// Main is the TestMain for a suite without other setup.
func Main(m *testing.M) {
	Enable()
	os.Exit(m.Run())
}
