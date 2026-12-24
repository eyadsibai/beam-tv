package testguard_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

func TestMain(m *testing.M) { testguard.Main(m) }

func TestTheOldStrictNameAloneStopsTheRun(t *testing.T) {
	const oldName, newName = "BEAM_" + "CONTRACT_STRICT=", "RIMOKON_CONTRACT_STRICT="
	for _, tc := range []struct {
		old, new string
		runs     bool
	}{{"", "", true}, {"", "1", true}, {"1", "1", true}, {"1", "", false}} {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), oldName+tc.old, newName+tc.new)
		if out, err := cmd.CombinedOutput(); (err == nil) != tc.runs {
			t.Errorf("old %q, new %q: %v, want it to run: %t\n%s", tc.old, tc.new, err, tc.runs, out)
		}
	}
}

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
