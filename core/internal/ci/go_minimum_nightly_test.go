package ci

import (
	"encoding/json"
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
	step := proofStep(t, job, "go build ./...")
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
	// The same steps as the release's, in the same order. The CI-only archive
	// cache changes neither package prerequisites nor the contracts. Exclude
	// just that exact setup step and the preparation step's cache plumbing.
	// Compare the remaining work whole (env, blank lines and all) but for the
	// names and the TAG they stamp in; checkout and setup-go by their first line
	// (TestCIAndReleaseUseOnePinnedGo pins the Go). The job env is not compared:
	// ARCH is checked above, and BEAM_NO_DISCOVERY comes from ci.yml's top level.
	const archiveSetup = "      - uses: ./.github/actions/apt-media-cache\n        id: media-archives\n"
	const archiveEnv = "        timeout-minutes: 12\n        env:\n          APT_ARCHIVE_CACHE: ${{ steps.media-archives.outputs.path }}\n"
	uncachedJob := strings.Replace(strings.Replace(job, archiveSetup, "", 1), archiveEnv, "", 1)
	// Native packages are checked separately on both architectures.
	releaseSteps, _ := beforeAndStep(t, release.jobs["linux"], "packaging/linux/build-and-check.sh")
	got, want := armSteps(uncachedJob), armSteps(releaseSteps)
	if len(got) != len(want) || len(want) < 4 {
		t.Fatalf("release-arm64 has %d steps, the release %d:\n%q\nwant:\n%q", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("release-arm64's step %d differs from the release's:\n%s\nwant:\n%s", i+1, got[i], want[i])
		}
	}
	for _, command := range []string{"command -v yt-dlp", "go -C core test"} {
		proofStep(t, releaseSteps, command)
	}
	ciWorkflowExcludes(t, "release-arm64", job, "continue-on-error", "|| true", "gh release", "upload-artifact")
	needs := ciNeeds.FindStringSubmatch(ci.jobs["test"])
	if needs == nil || !slices.Contains(strings.Split(needs[1], ", "), "release-arm64") {
		t.Error("the required test gate does not need release-arm64")
	}
	// A tag push skips it: the release then runs its own arm64 contracts, and
	// the Linux tag gate (linux-check.sh) mustn't wait for this one.
	if !strings.HasSuffix(ciPlanPush, "\narm=false\n") || !strings.HasSuffix(ciPlanAll, "\narm=true\n") {
		t.Error("the plan must skip release-arm64 on a push and run it nightly")
	}
	required := regexp.MustCompile(`(?m)^required='([^']*)'$`).FindStringSubmatch(ciPlanRead(t, ".github/linux-check.sh"))
	var tagJobs []string
	if required == nil || json.Unmarshal([]byte(required[1]), &tagJobs) != nil || len(tagJobs) == 0 {
		t.Fatal("linux-check.sh has no required job list")
	}
	if slices.Contains(tagJobs, "release-arm64") {
		t.Error("the Linux tag gate must not require release-arm64")
	}
}

// armSteps lists a job's steps: an action by its first line, "uses: ...", and
// what's run whole, but for its name and TAG.
func armSteps(job string) []string {
	tag := regexp.MustCompile(`(?m)^          TAG: .*$`)
	var steps []string
	for _, step := range strings.Split(job, "\n      - ")[1:] {
		if strings.HasPrefix(step, "uses: ") {
			step, _, _ = strings.Cut(step, "\n")
		} else {
			step = tag.ReplaceAllString(armStep(withoutName(step)), "TAG")
		}
		steps = append(steps, step)
	}
	return steps
}

// armStep is a step up to its last line of its own: a job's last step would
// otherwise run on into the comment before the next job.
func armStep(step string) string {
	lines := strings.Split(step, "\n")
	end := 1
	for i, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, "        ") {
			break
		}
		end = i + 2
	}
	return strings.Join(lines[:end], "\n")
}
