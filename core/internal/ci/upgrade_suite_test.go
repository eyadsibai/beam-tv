package ci

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// contract/upgrade skips unless it's given the last release's program. A job has to give it that
// one, checked, or the suite would pass without testing anything.
func TestCIUpgradesFromAPublishedProgram(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	contracts, step, found := strings.Cut(nativeJob(t, string(workflow), "contract-go"), "      - name: Upgrade from v0.12.0's published program\n")
	if !found {
		t.Fatal("contract-go doesn't run the upgrade suite")
	}
	step, _, _ = strings.Cut(step, "\n      - ")
	// All of it, line by line: a line that's commented out or followed by || true isn't the same
	_, script, _ := strings.Cut(step, "        run: |\n")
	script, _, _ = strings.Cut(script, "\n\n")
	want := `          curl -fsSL --retry 5 --retry-all-errors -o "$RUNNER_TEMP/v0.12.0" \
            https://github.com/eyadsibai/beam-tv/releases/download/v0.12.0/beam-linux-amd64
          echo "$SHA256  $RUNNER_TEMP/v0.12.0" | sha256sum --check --strict
          RIMOKON_FROM="$RUNNER_TEMP/v0.12.0" RIMOKON_BIN="$GITHUB_WORKSPACE/.local/bin/beam" RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 \
            go test -count=1 -v -parallel 12 ./internal/contract/upgrade`
	if script != want {
		t.Errorf("the upgrade step runs\n%s\nnot\n%s", script, want)
	}
	if !regexp.MustCompile(`(?m)^          SHA256: [0-9a-f]{64}$`).MatchString(step) {
		t.Error("the published program's hash isn't pinned")
	}
	// Once, in the shard without the caster's tests. No other condition, and a failure counts
	if !strings.HasPrefix(step, "        if: matrix.shard == 'other'\n") || strings.Count(step, "if:") != 1 || strings.Contains(step, "continue-on-error:") {
		t.Error("the upgrade suite must run in the shard \"other\", and report failure")
	}
	// Not beside the other contracts: it would slow them
	if strings.Contains(contracts, "RIMOKON_FROM") {
		t.Error("the upgrade suite runs beside the other contracts")
	}
}
