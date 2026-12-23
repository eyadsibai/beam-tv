package testguard_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

func TestMain(m *testing.M) { testguard.Main(m) }

func TestAnOldNameAloneStopsTheRun(t *testing.T) {
	names := []string{"CONTRACT_STRICT", "BIN", "TEST_OWN_NETWORK"}
	for _, name := range names {
		for _, tc := range []struct {
			old, new string
			runs     bool
		}{{"", "", true}, {"", "1", true}, {"1", "1", true}, {"1", "", false}} {
			cmd := exec.Command(os.Args[0], "-test.run=^$")
			cmd.Env = os.Environ()
			for _, other := range names { // this run may have them set
				cmd.Env = append(cmd.Env, "BEAM_"+other+"=", "RIMOKON_"+other+"=")
			}
			cmd.Env = append(cmd.Env, "BEAM_"+name+"="+tc.old, "RIMOKON_"+name+"="+tc.new)
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.runs {
				t.Errorf("%s: old %q, new %q: %v, want it to run: %t\n%s", name, tc.old, tc.new, err, tc.runs, out)
			}
			if !tc.runs && !strings.Contains(string(out), "RIMOKON_"+name) {
				t.Errorf("%s: it doesn't name the new variable: %s", name, out)
			}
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
