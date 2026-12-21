package testguard_test

import (
	"os"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/testguard"
)

func TestMain(m *testing.M) { testguard.Main(m) }

func TestEnableOverridesDiscoveryOptIn(t *testing.T) {
	if got := os.Getenv("BEAM_NO_DISCOVERY"); got != "1" {
		t.Fatalf("TestMain discovery guard=%q", got)
	}
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	testguard.Enable()
	if got := os.Getenv("BEAM_NO_DISCOVERY"); got != "1" {
		t.Errorf("Enable discovery guard=%q", got)
	}
}
