// Package testguard sets the default discovery boundary for native test suites.
package testguard

import (
	"fmt"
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
	RefuseOldName()
	Enable()
	os.Exit(m.Run())
}

// RefuseOldName stops a run that sets only the old name of a variable that decides what is
// tested: nothing reads that, so tests would be skipped, or test another program, without a word.
// (With both set, as the release has it for older tags, the new one counts.)
func RefuseOldName() {
	for _, name := range []string{"CONTRACT_STRICT", "BIN", "TEST_OWN_NETWORK"} {
		if os.Getenv("BEAM_"+name) != "" && os.Getenv("RIMOKON_"+name) == "" {
			fmt.Fprintf(os.Stderr, "BEAM_%s is now RIMOKON_%s, and nothing reads the old name: set the new one\n", name, name)
			os.Exit(1)
		}
	}
}
