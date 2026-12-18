package ci

import (
	"os"
	"strings"
	"testing"
)

func TestRemainingPythonSuitesUseStagedNativeSimulators(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"unit", "contract-go", "macos-unit", "macos-contract-go"} {
		t.Run(name, func(t *testing.T) {
			job := nativeJob(t, string(workflow), name)
			stage := strings.Index(job, `sh .github/stage-test-simulators.sh "$RUNNER_TEMP/beam-simulators"`)
			export := strings.Index(job, `echo "BEAM_SIM_DIR=$RUNNER_TEMP/beam-simulators" >> "$GITHUB_ENV"`)
			tests := strings.Index(job, "python3 -B .github/test-shards.py run")
			if stage < 0 || export <= stage || tests <= export {
				t.Fatal("native simulator executables must be staged and exposed before the Python suite runs")
			}
		})
	}
}

func TestNativeTestExecutablesAreNotShippedByNix(t *testing.T) {
	flake, err := os.ReadFile("../../../flake.nix")
	if err != nil {
		t.Fatal(err)
	}
	text := string(flake)
	if !strings.Contains(text, "rm $out/bin/") || !strings.Contains(text, "$out/bin/contract-shards") {
		t.Error("the Go contract shard planner is a test-only command")
	}
	_, tail, hasCheck := strings.Cut(text, "checkPhase = ")
	checkPhase, _, hasEnd := strings.Cut(tail, "runHook postCheck")
	if !hasCheck || !hasEnd {
		t.Fatal("Nix's package check phase is missing")
	}
	for _, want := range []string{
		`export BEAM_SIM_DIR="$TMPDIR/beam-simulators"`,
		`sh .github/stage-test-simulators.sh "$BEAM_SIM_DIR"`,
	} {
		if !strings.Contains(checkPhase, want) {
			t.Errorf("Nix needs its check-only native simulator executables: missing %q", want)
		}
	}
	if strings.Index(checkPhase, "stage-test-simulators.sh") >= strings.Index(checkPhase, "python3 -B -m unittest discover -s tests") {
		t.Error("Nix must stage the native simulators before Python checks")
	}
}
