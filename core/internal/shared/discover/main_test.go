package discover

import (
	"os"
	"testing"
)

// TestMain turns discovery off for every test here, whatever the environment says (0 turns it
// on): one that needs it on sets it itself, and gives its own networks.
func TestMain(m *testing.M) {
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}
