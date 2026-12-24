package ci

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

const casterContractMatrix = "    strategy:\n      fail-fast: false\n      matrix:\n        shard: [\"other\", \"caster-1\", \"caster-2\"]\n"

func validateCasterContractMatrix(job, mode string) error {
	_, strategy, present := strings.Cut(job, "    strategy:\n")
	if end := regexp.MustCompile(`(?m)^    [^ ]`).FindStringIndex(strategy); end != nil {
		strategy = strategy[:end[0]]
	}
	if !present || "    strategy:\n"+strategy != casterContractMatrix {
		return fmt.Errorf("need the exact three independent contract runners")
	}
	header, steps, ok := strings.Cut(job, "    steps:\n")
	if !ok || strings.Contains(header, "\n    continue-on-error:") || strings.Contains(header, "\n    name:") {
		return fmt.Errorf("matrix may not suppress failures or change release check names")
	}
	var stepName, want string
	switch mode {
	case "normal":
		stepName = "Go contract tests against the release-style beam"
		want = `        working-directory: core
        run: |
          RIMOKON_BIN="$GITHUB_WORKSPACE/.local/bin/beam" RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 \
            go run ./cmd/contract-shards linux run normal "${{ matrix.shard }}"`
	case "loopback":
		stepName = "Contract tests in Go, with one loopback address, as on a Mac"
		want = `        working-directory: core
        run: RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 RIMOKON_TEST_ONE_LOOPBACK=1 go run ./cmd/contract-shards linux run loopback "${{ matrix.shard }}"`
	default:
		return fmt.Errorf("unknown mode %s", mode)
	}
	marker := "      - name: " + stepName + "\n"
	if strings.Count(steps, marker) != 1 {
		return fmt.Errorf("expected exactly one contract execution step")
	}
	_, tail, _ := strings.Cut(steps, marker)
	step, _, _ := strings.Cut(tail, "\n      - ")
	// Comments at the step/job indentation belong to the following item.
	// Do not discard executable lines or settings within the step.
	if next := regexp.MustCompile(`(?m)^ {2,6}#`).FindStringIndex(step); next != nil {
		step = step[:next[0]]
	}
	if strings.TrimSpace(step) != strings.TrimSpace(want) {
		return fmt.Errorf("every matrix runner must execute its exact strict command")
	}
	if mode == "normal" {
		_, fixed, exists := strings.Cut(steps, "      - name: LG and DLNA fixed ports in two overlapping runs\n")
		if !exists || !strings.HasPrefix(fixed, "        if: needs.plan.outputs.twice != 'false' && matrix.shard == 'other'\n") {
			return fmt.Errorf("the overlapping LG/DLNA check must run on the non-caster runner exactly once")
		}
	}
	return nil
}

func TestLinuxCasterContractMatrices(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	for _, tc := range []struct{ name, mode string }{{"contract-go", "normal"}, {"contract-one-loopback", "loopback"}} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateCasterContractMatrix(w.jobs[tc.name], tc.mode); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLinuxCasterContractMatrixRefusesDroppedOrSkippedRunners(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	for _, tc := range []struct{ name, mode string }{{"contract-go", "normal"}, {"contract-one-loopback", "loopback"}} {
		t.Run(tc.name, func(t *testing.T) {
			job := w.jobs[tc.name]
			for _, change := range []struct{ name, from, to string }{
				{"missing shard", `"other", "caster-1", "caster-2"`, `"other", "caster-1"`},
				{"duplicate shard", `"other", "caster-1", "caster-2"`, `"other", "caster-1", "caster-1"`},
				{"matrix exclusion", `"other", "caster-1", "caster-2"]`, `"other", "caster-1", "caster-2"]` + "\n        exclude:\n          - shard: caster-2"},
				{"cancel other tests", "fail-fast: false", "fail-fast: true"},
				{"ignore failed matrix", "    strategy:\n", "    continue-on-error: true\n    strategy:\n"},
				{"skip execution", "        working-directory: core\n        run: ", "        if: matrix.shard != 'caster-2'\n        working-directory: core\n        run: "},
				{"wrong shard", `"${{ matrix.shard }}"`, `"other"`},
				{"disable strict contracts", "RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1", "RIMOKON_CONTRACT_STRICT=0 RIMOKON_TEST_OWN_NETWORK=1"},
			} {
				t.Run(change.name, func(t *testing.T) {
					// Only mutate the execution step when the provisioning
					// steps also have a working-directory and a run command.
					target := job
					if change.name == "skip execution" {
						marker := "      - name: Go contract tests against the release-style beam\n"
						if tc.mode == "loopback" {
							marker = "      - name: Contract tests in Go, with one loopback address, as on a Mac\n"
						}
						before, after, ok := strings.Cut(job, marker)
						if !ok {
							t.Fatal("missing execution step")
						}
						target = before + marker + strings.Replace(after, change.from, change.to, 1)
					} else {
						target = strings.Replace(job, change.from, change.to, 1)
					}
					if target == job {
						t.Fatalf("plant didn't change workflow: %q", change.from)
					}
					if err := validateCasterContractMatrix(target, tc.mode); err == nil {
						t.Fatal("unsafe workflow edit passed")
					}
				})
			}
		})
	}
}
