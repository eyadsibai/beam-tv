package ci

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// go.mod's go line is the oldest Go that builds Beam. A pull request builds
// and vets with exactly that release, so a call into a newer standard
// library fails there instead of on main (#610).
func TestPullRequestsBuildWithGoModMinimum(t *testing.T) {
	line := regexp.MustCompile(`(?m)^go (\S+)$`).FindStringSubmatch(ciPlanRead(t, "core/go.mod"))
	if line == nil {
		t.Fatal("core/go.mod has no go line")
	}
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(line[1]) {
		t.Fatalf("core/go.mod's go line %q names no release: give it a patch version", line[1])
	}
	minimum := "go" + line[1]
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	job, ok := w.jobs["go-minimum"]
	if !ok {
		t.Fatal("CI has no go-minimum job")
	}
	step := proofStep(t, job, "Build and vet with go.mod's minimum Go")
	// GOTOOLCHAIN with no +auto runs that release and never moves up from it.
	proofLines(t, step,
		"working-directory: core",
		"GOTOOLCHAIN: "+minimum,
		`test "$(go env GOVERSION)" = `+minimum,
		"go build ./...",
		"go vet ./...",
		"GOOS=darwin go vet ./...",
	)
	script := ciWorkflowScript(t, step)
	if strings.Index(script, "go env GOVERSION") > strings.Index(script, "go build ./...") {
		t.Error("check the running Go before building with it")
	}
	ciWorkflowExcludes(t, "go-minimum", job, "continue-on-error", "|| true", "go test", "+auto")
	if !regexp.MustCompile(`(?m)^    runs-on: ubuntu-`).MatchString(job) {
		t.Error("go-minimum runs on Linux, like the go job")
	}
}

// The release's arm64 contract run must not happen for the first time on a
// tag (#610). CI runs the release's own arm64 steps nightly and on a pull
// request that changes the release workflow, never on an ordinary pull
// request: like the Macs, arm64 runners are few.
func TestNightlyRunsTheReleaseArm64Contracts(t *testing.T) {
	ci := ciWorkflowRead(t, ".github/workflows/ci.yml")
	release := ciWorkflowRead(t, ".github/workflows/release.yml")
	job, ok := ci.jobs["release-arm64"]
	if !ok {
		t.Fatal("CI has no release-arm64 job")
	}
	proofLines(t, job,
		"runs-on: ubuntu-24.04-arm",
		"ARCH: arm64",
		"if: ${{ !cancelled() && needs.plan.outputs.arm != 'false' }}",
	)
	if !strings.Contains(release.jobs["linux"], "            runner: ubuntu-24.04-arm\n") {
		t.Error("the release's arm64 runner changed: change release-arm64's too")
	}
	// The same shell as the release's, so the copy can't drift from it.
	for _, name := range []string{"Prepare sealed native contract tools", "Build, test and smoke-test the release binary"} {
		want := ciWorkflowScript(t, proofStep(t, release.jobs["linux"], name))
		if got := ciWorkflowScript(t, proofStep(t, job, name)); got != want {
			t.Errorf("release-arm64's %q differs from the release's:\n%s\nwant:\n%s", name, got, want)
		}
	}
	ciWorkflowExcludes(t, "release-arm64", job, "continue-on-error", "|| true", "gh release", "upload-artifact")
	needs := ciNeeds.FindStringSubmatch(ci.jobs["test"])
	if needs == nil || !slices.Contains(strings.Split(needs[1], ", "), "release-arm64") {
		t.Error("the required test gate does not need release-arm64")
	}
	// A tag push skips it: the release then runs its own arm64 contracts, and
	// the Linux tag gate (linux-check.sh) doesn't wait for this one.
	if !strings.HasSuffix(ciPlanPush, "\narm=false\n") || !strings.HasSuffix(ciPlanAll, "\narm=true\n") {
		t.Error("the plan must skip release-arm64 on a push and run it nightly")
	}
	if slices.Contains(linuxTagJobs(t), "release-arm64") {
		t.Error("the Linux tag gate must not require release-arm64")
	}
}
