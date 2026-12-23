package ci

import (
	"os"
	"strings"
	"testing"
)

func TestNativeCIHasNoRetiredSimulatorStaging(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stage-test-simulators.sh", "RIMOKON_SIM_DIR"} {
		if strings.Contains(string(workflow), name) {
			t.Errorf("retired Python fixture staging still appears in CI: %s", name)
		}
	}

}

func TestNativeTestExecutablesAreNotShippedByNix(t *testing.T) {
	flake := ciPlanRead(t, "flake.nix")
	if !strings.Contains(flake, "rm $out/bin/*-sim $out/bin/contract-shards") {
		t.Error("native simulators and the Go contract shard planner must remain test-only")
	}
	ciWorkflowExcludes(t, "Nix checks", ciNixCheckPhase(t), "stage-test-simulators.sh", "RIMOKON_SIM_DIR")
}

// The wrapper is built with stdenvNoCC. Native checks must use the same
// offline, compiler-free toolchain and scratch cache as its full contracts.
func TestNixWrapperNativeChecksRunWithoutACompiler(t *testing.T) {
	phase := ciNixCheckPhase(t)
	before, _, found := strings.Cut(phase, "${ownNetwork} ${go}/bin/go -C core test")
	if !found {
		t.Fatal("Nix's native wrapper unit checks are missing")
	}
	exported := map[string]bool{}
	for _, line := range strings.Split(before, "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "export "); ok {
			for _, value := range strings.Fields(rest) {
				exported[value] = true
			}
		}
	}
	for _, want := range []string{"CGO_ENABLED=0", "GOPROXY=off", "GOTOOLCHAIN=local",
		"BEAM_NO_DISCOVERY=1", "RIMOKON_CONTRACT_STRICT=1", "RIMOKON_BIN=${beam-core}/bin/beam", `GOCACHE="$TMPDIR/beam-go-cache"`} {
		if !exported[want] {
			t.Errorf("Nix must export %s before its native checks", want)
		}
	}
}
