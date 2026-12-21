package main

import (
	"os"
	"strings"
	"testing"
)

// TestMain never runs the tests when something starts this program as it would start beam-core
// (beam --sleep-timer ...): see internal/cli's.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-test.") {
		os.Exit(97)
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}
