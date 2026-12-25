package ci

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// goShards are the parts of each Linux job that runs Go tests, by the planner's mode.
var goShards = []struct{ job, mode, shards string }{
	{"contract-go", "normal", `"other", "caster"`},
	{"contract-one-loopback", "loopback", `"other", "caster"`},
	{"go", "race", `"contracts", "rest"`},
}

func goShardMatrix(shards string) string {
	return "    strategy:\n      fail-fast: false\n      matrix:\n        shard: [" + shards + "]\n"
}

const (
	casterContractRun = "go run ./cmd/contract-shards linux run " // and the mode
	fixedPortsRun     = `go test -count=1 -p 1 -v -run "$selected" ./internal/contract/lg ./internal/contract/dlna`
)

func validateCasterContractMatrix(job, mode, shards string) error {
	_, strategy, present := strings.Cut(job, "    strategy:\n")
	if end := regexp.MustCompile(`(?m)^    [^ ]`).FindStringIndex(strategy); end != nil {
		strategy = strategy[:end[0]]
	}
	if !present || "    strategy:\n"+strategy != goShardMatrix(shards) {
		return fmt.Errorf("need the exact shards on independent runners")
	}
	header, _, ok := strings.Cut(job, "    steps:\n")
	if !ok || strings.Contains(header, "\n    continue-on-error:") || strings.Contains(header, "\n    name:") {
		return fmt.Errorf("matrix may not suppress failures or change release check names")
	}
	var want string
	switch mode {
	case "normal":
		want = `        working-directory: core
        run: |
          RIMOKON_BIN="$GITHUB_WORKSPACE/.local/bin/beam" RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 \
            go run ./cmd/contract-shards linux run normal "${{ matrix.shard }}"`
	case "loopback":
		want = `        working-directory: core
        run: RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 RIMOKON_TEST_ONE_LOOPBACK=1 go run ./cmd/contract-shards linux run loopback "${{ matrix.shard }}"`
	case "race":
		want = `        working-directory: core
        # -race: some tests (the YouTube lounge's lock) catch their bug only with it; ~15 s more
        # Every package once: the contracts in one shard, all others in the other
        run: RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 go run ./cmd/contract-shards linux run race "${{ matrix.shard }}"`
	default:
		return fmt.Errorf("unknown mode %s", mode)
	}
	_, step, err := findStep(job, casterContractRun+mode)
	if err != nil {
		return err
	}
	// Comments at the step/job indentation belong to the following item.
	// Do not discard executable lines or settings within the step.
	if next := regexp.MustCompile(`(?m)^ {2,6}#`).FindStringIndex(step); next != nil {
		step = step[:next[0]]
	}
	if strings.TrimSpace(step) != strings.TrimSpace(want) {
		return fmt.Errorf("every matrix runner must execute its exact strict command")
	}
	if mode == "race" {
		// What isn't a test of a shard's own runs once, on the one that tests the code it checks
		for _, name := range []string{"gofmt", "go vet", "Proxy DNS lookup in the Linux release build", "Cross-compile"} {
			if !strings.Contains(job, "      - name: "+name+"\n        if: matrix.shard == 'rest'\n") {
				return fmt.Errorf("%s must run on one shard, exactly once", name)
			}
		}
		if n := strings.Count(job, "        if:"); n != 4 {
			return fmt.Errorf("%d steps have a condition, want 4", n)
		}
	}
	if mode == "normal" {
		_, fixed, err := findStep(job, fixedPortsRun)
		if err != nil || !strings.HasPrefix(fixed, "        if: needs.plan.outputs.twice != 'false' && matrix.shard == 'other'\n") {
			return fmt.Errorf("the overlapping LG/DLNA check must run on the non-caster runner exactly once")
		}
	}
	return nil
}

func TestLinuxCasterContractMatrices(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	for _, tc := range goShards {
		t.Run(tc.job, func(t *testing.T) {
			if err := validateCasterContractMatrix(w.jobs[tc.job], tc.mode, tc.shards); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLinuxCasterContractMatrixRefusesDroppedOrSkippedRunners(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	for _, tc := range goShards {
		t.Run(tc.job, func(t *testing.T) {
			job := w.jobs[tc.job]
			first, last, _ := strings.Cut(tc.shards, ", ")
			for _, change := range []struct{ name, from, to string }{
				{"missing shard", tc.shards, first},
				{"duplicate shard", tc.shards, first + ", " + first},
				{"matrix exclusion", tc.shards + "]", tc.shards + "]\n        exclude:\n          - shard: " + last},
				{"cancel other tests", "fail-fast: false", "fail-fast: true"},
				{"ignore failed matrix", "    strategy:\n", "    continue-on-error: true\n    strategy:\n"},
				{"skip execution", "        working-directory: core\n", "        if: matrix.shard != " + last + "\n        working-directory: core\n"},
				{"wrong shard", `"${{ matrix.shard }}"`, first},
				{"disable strict contracts", "RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1", "RIMOKON_CONTRACT_STRICT=0 RIMOKON_TEST_OWN_NETWORK=1"},
			} {
				t.Run(change.name, func(t *testing.T) {
					// Only mutate the execution step when the provisioning
					// steps also have a working-directory and a run command.
					target := job
					if change.name == "skip execution" {
						step := proofStep(t, job, casterContractRun+tc.mode)
						target = strings.Replace(job, step, strings.Replace(step, change.from, change.to, 1), 1)
					} else {
						target = strings.Replace(job, change.from, change.to, 1)
					}
					if target == job {
						t.Fatalf("plant didn't change workflow: %q", change.from)
					}
					if err := validateCasterContractMatrix(target, tc.mode, tc.shards); err == nil {
						t.Fatal("unsafe workflow edit passed")
					}
				})
			}
		})
	}
}
