package ci

import (
	"os"
	"strings"
	"testing"
)

// The retained E2E journeys resolve both native simulators before entering
// their sealed network. The LG adapter also verifies its executable with --help.
func TestE2EPreparesTheSimulatorsItActuallyUses(t *testing.T) {
	python, err := os.ReadFile("../../../tests/e2e/e2e.py")
	if err != nil {
		t.Fatal(err)
	}
	_, prepare, found := strings.Cut(string(python), "\ndef prepare():\n")
	if !found {
		t.Fatal("missing E2E prepare entry point")
	}
	prepare, _, _ = strings.Cut(prepare, "\nif __name__")
	lg := strings.Index(prepare, "argv = lg.sim_argv()")
	warm := strings.Index(prepare, `subprocess.run([*argv, "--help"]`)
	sonos := strings.Index(prepare, `sim_binary("sonos-sim")`)
	if lg < 0 || warm <= lg {
		t.Error("prepare must resolve and check the native LG simulator before the seal")
	}
	if sonos < 0 {
		t.Error("prepare must resolve the native Sonos simulator")
	}
	adapter, err := os.ReadFile("../../../tests/contract/lg_harness.py")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(adapter), `sim_binary("lg-sim")`) {
		t.Error("the LG adapter must use the shared native simulator resolver")
	}

	runner, err := os.ReadFile("../../../tests/e2e/run")
	if err != nil {
		t.Fatal(err)
	}
	shell := string(runner)
	lgBuild := strings.Index(shell, "./cmd/lg-sim")
	sonosBuild := strings.Index(shell, "./cmd/sonos-sim")
	preflight := strings.Index(shell, "python3 -B tests/e2e/e2e.py --prepare")
	seal := strings.Index(shell, "unshare --user --map-current-user")
	if lgBuild < 0 || sonosBuild < 0 || preflight <= lgBuild || preflight <= sonosBuild || seal <= preflight {
		t.Error("the runner must stage and prepare both native simulators before unshare")
	}
}
