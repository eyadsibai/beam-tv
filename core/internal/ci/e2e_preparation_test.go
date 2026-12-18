package ci

import (
	"os"
	"strings"
	"testing"
)

// While the retained Python E2E journeys use lg.Sim, its Python dependencies
// must be prepared before entering the sealed network. Sonos uses the staged
// native simulator alone.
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
	legacy := strings.Index(prepare, "argv = lg.sim_argv()")
	warm := strings.Index(prepare, `subprocess.run([*argv, "--help"]`)
	sonos := strings.Index(prepare, `sim_binary("sonos-sim")`)
	if legacy < 0 || warm <= legacy {
		t.Error("prepare must warm the Python LG simulator with --help before the seal")
	}
	if sonos < 0 || strings.Contains(prepare, `"lg-sim"`) {
		t.Error("prepare must resolve only the native Sonos simulator")
	}

	runner, err := os.ReadFile("../../../tests/e2e/run")
	if err != nil {
		t.Fatal(err)
	}
	shell := string(runner)
	build := strings.Index(shell, "./cmd/sonos-sim")
	preflight := strings.Index(shell, "python3 -B tests/e2e/e2e.py --prepare")
	seal := strings.Index(shell, "unshare --user --map-current-user")
	if build < 0 || preflight <= build || seal <= preflight || strings.Contains(shell, "./cmd/lg-sim") {
		t.Error("the runner must stage only Sonos and prepare both simulators before unshare")
	}
}
