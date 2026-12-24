package ci

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func nativeJob(t *testing.T, workflow, name string) string {
	t.Helper()
	_, rest, found := strings.Cut(workflow, "\n  "+name+":\n")
	if !found {
		t.Fatalf("missing %s job", name)
	}
	if next := regexp.MustCompile(`(?m)^  [a-z][\w-]*:\n`).FindStringIndex(rest); next != nil {
		return rest[:next[0]]
	}
	return rest
}

func TestMacContractShardsUseReleaseArtifact(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "macos-contract-go")
	for _, want := range []string{
		`name: macos-contract-go (${{ matrix.shard }}/3)`,
		`shard: [1, 2, 3]`,
		`CGO_ENABLED=0 go build -trimpath -o ../.local/bin/beam ./cmd/rimokon`,
	} {
		if !strings.Contains(job, want) {
			t.Errorf("native contract artifact job is missing %q", want)
		}
	}
	const stepName = "      - name: Sharded Go contract tests against the built beam\n"
	before, after, found := strings.Cut(job, stepName)
	if !found {
		t.Fatal("each native shard must run the release-artifact Go contract planner")
	}
	step, _, _ := strings.Cut(after, "\n      - ")
	for _, want := range []string{
		`working-directory: core`,
		`RIMOKON_BIN: ${{ github.workspace }}/.local/bin/beam`,
		`RIMOKON_CONTRACT_STRICT: "1"`,
		`go run ./cmd/contract-shards run job:${{ strategy.job-index }}/${{ strategy.job-total }}`,
	} {
		if !strings.Contains(step, want) {
			t.Errorf("native shard misses %q", want)
		}
	}
	if strings.Contains(step, "if:") || strings.Contains(step, "continue-on-error:") {
		t.Error("all planned native contract shards must run and report failure")
	}
	if !strings.Contains(before, "go build -trimpath -o ../.local/bin/beam") {
		t.Error("release artifact must be built before the shards run")
	}
	if strings.Contains(job, "./internal/contract/...") {
		t.Error("the native job still contains a duplicate full Go suite")
	}
	if strings.Count(job, "go run ./cmd/contract-shards run") != 1 {
		t.Error("want one complete planned Go package shard per native job")
	}
	if !strings.Contains(job, "RIMOKON_BIN= RIMOKON_CONTRACT_STRICT=1 go test -count=1 -p 1 -run '^TestInstalledBinaryAndAliases$' ./internal/contract") {
		t.Error("the distinct source-built harness path must still be checked")
	}
}

// The Go cache tracks inputs under the Go module. The contract and source
// tests also inspect QML, Swift, shell and CI files above that directory.
func TestLinuxGoJobChecksExternalSourceWithoutResultCache(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "go")
	const want = "RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 go test -timeout 25m -race -count=1 ./..."
	if !strings.Contains(job, "run: "+want) {
		t.Fatalf("the Linux Go job must check external source without result caching: want %s", want)
	}
}
