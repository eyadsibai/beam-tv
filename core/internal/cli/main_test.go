package cli

import (
	"os"
	"strings"
	"testing"
)

// TestMain never runs the tests when something starts this program as it would start beam
// (beam ..., --sleep-timer ...): os.Executable() is the tests here, and a sleep timer that ran
// it started them all again, timers and all, without end.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-test.") {
		os.Exit(97)
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Setenv("BEAM_TEST_KEY_WAIT", "3600") // no key is too old for a slow computer
	os.Exit(m.Run())
}
