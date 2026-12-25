package ci

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Both AUR packages consume the source tree (including the Go tests and
// install-files.sh inputs). An unrestricted change trigger remains correct if a
// future source or packaging script reads another path.
func TestAURWorkflowCoversAllSourceInputs(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/aur.yml")
	if regexp.MustCompile(`(?m)^\s+paths(?:-ignore)?:`).MatchString(w.head) {
		t.Error("AUR filters can omit inputs to check() or install-files.sh; run on every change")
	}
	ciWorkflowContains(t, "AUR triggers", w.head, "\n  push:", "\n  pull_request:")
}

func TestCIAndReleaseUseOnePinnedGo(t *testing.T) {
	workflows, err := os.ReadDir(filepath.Join(packagingRoot(t), ".github/workflows"))
	if os.IsNotExist(err) {
		t.Skip("a package's source without .github")
	}
	if err != nil {
		t.Fatal(err)
	}
	var version string
	for _, entry := range workflows {
		if entry.IsDir() || !slices.Contains([]string{".yml", ".yaml"}, filepath.Ext(entry.Name())) {
			continue
		}
		path := filepath.Join(".github/workflows", entry.Name())
		for _, pin := range workflowGoPins(t, path, ciPlanRead(t, path)) {
			if version == "" {
				version = pin
			} else if pin != version {
				t.Errorf("%s uses Go %s, expected %s", path, pin, version)
			}
		}
	}
	if version == "" {
		t.Fatal("no pinned Go setup step found")
	}
}

// Each setup-go action must have its own exact pin. Walk the workflow's
// block-style step and input indentation. Refuse unrecognized forms rather
// than accidentally letting another step's version satisfy the check.
func workflowGoPins(t *testing.T, path, text string) []string {
	t.Helper()
	versionPattern := regexp.MustCompile(`^[ \t]+['"]?go-version['"]?\s*:\s*['"]?([0-9]+\.[0-9]+\.[0-9]+)['"]?\s*(?:#.*)?$`)
	setupPattern := regexp.MustCompile(`^(?:- )?['"]?uses['"]?\s*:\s*['"]?actions/setup-go@`)
	alternative := regexp.MustCompile(`^['"]?go-version-file['"]?\s*:`)
	lines := strings.Split(text, "\n")
	var pins []string
	indent := func(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }
	for i, line := range lines {
		if !strings.Contains(strings.ToLower(line), "actions/setup-go@") {
			continue
		}
		if !setupPattern.MatchString(strings.TrimSpace(line)) {
			t.Errorf("%s:%d: unrecognized setup-go step", path, i+1)
			continue
		}
		start := i
		for start >= 0 && !strings.HasPrefix(strings.TrimSpace(lines[start]), "- ") {
			start--
		}
		if start < 0 {
			t.Errorf("%s:%d: setup-go is outside a step", path, i+1)
			continue
		}
		stepIndent, withIndent := indent(lines[start]), -1
		var pin string
		for _, setting := range lines[start+1:] {
			trimmed := strings.TrimSpace(setting)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			level := indent(setting)
			if level <= stepIndent {
				break
			}
			if level == stepIndent+2 && (trimmed == "with:" || trimmed == "'with':" || trimmed == `"with":`) {
				withIndent = level
			} else if level <= withIndent {
				withIndent = -1
			} else if withIndent >= 0 && level == withIndent+2 {
				if alternative.MatchString(trimmed) {
					t.Errorf("%s:%d: setup-go must use an exact go-version, not go-version-file", path, i+1)
				}
				if match := versionPattern.FindStringSubmatch(setting); len(match) == 2 {
					if pin != "" {
						t.Errorf("%s:%d: duplicate Go pin", path, i+1)
					}
					pin = match[1]
				}
			}
		}
		if pin == "" {
			t.Errorf("%s:%d: setup-go has no exact Go version", path, i+1)
			continue
		}
		pins = append(pins, pin)
	}
	return pins
}

// Every job and step of the release workflow must retain GitHub's implicit
// success gate. Scan the entire source, including quoted keys, inline maps
// and multiline expressions, instead of relying on the job/step slicer.
// The deliberately conservative policy has no YAML/runtime dependency.
func TestReleaseCannotIgnoreFailedJobs(t *testing.T) {
	raw := ciPlanRead(t, ".github/workflows/release.yml")
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bcontinue-on-error\b`),
		regexp.MustCompile(`(?i)\b(?:always|cancelled|failure)\s*\(`),
	} {
		for _, m := range re.FindAllStringIndex(raw, -1) {
			t.Errorf("release.yml:%d: failure override %q is forbidden", strings.Count(raw[:m[0]], "\n")+1, raw[m[0]:m[1]])
		}
	}
}

var (
	releaseShellMask = regexp.MustCompile(`\|\|\s*(?:(?:builtin|command)\s+)?(?:(?:/usr)?/bin/)?(?:true|:)(?:[\s;)]|$)|\|\|\s*(?:exit|return)\s+0\b|\|\|\s*\{\s*(?:true|:)\s*;\s*\}|\|\|\s*(?:echo|printf)\b|\bset\s+(?:(?:[-+]o\s+[a-z]+|[-+][A-Za-z]+)\s+)*\+[A-Za-z]*e|\bset\s+(?:(?:[-+]o\s+[a-z]+|[-+][A-Za-z]+)\s+)*\+o\s+(?:errexit|pipefail)\b|^\s*['"]?shell['"]?\s*:.*\{0\}`)
	// "Nothing to commit" is the one success "|| exit 0" stands for: the AUR
	// and tap pushes, which test nothing.
	releaseNothingToCommit = regexp.MustCompile(`^\s*git commit\b(?:[^;&|]|\|[^|])*\|\|\s*exit 0\s*$`)
)

// releaseShellMasks lists the shell that would let a failed command pass: a
// "|| true", "|| echo" or "|| printf" fallback, "|| exit 0" (but after git commit),
// errexit or pipefail turned off, or a custom shell template, which runs
// without bash -e. Comment lines don't count.
func releaseShellMasks(text string) []string {
	var found []string
	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if m := releaseShellMask.FindString(line); m != "" && !(strings.Contains(m, "exit") && releaseNothingToCommit.MatchString(line)) {
			found = append(found, fmt.Sprintf("%d: %q", i+1, strings.TrimSpace(m)))
		}
	}
	return found
}

func TestReleaseShellMaskFixtures(t *testing.T) {
	for _, masked := range []string{
		"go test ./... || true", "go test||true", "check-files.sh || :", "go vet || /bin/true", "(go test || true)", "go test || true; echo",
		"set +e", "set -u +e", "set +eu", "  set +o errexit", "set +o pipefail", "set -u +o errexit", "shell: bash {0}", "        shell: 'sh -e {0}'",
		"go test || exit 0", "check-files.sh || echo skipped", "go test || printf failed", "check-files.sh||printf skipped", "go test || builtin true", "go test || command :", "git commit -m x || exit 0 # but go test ran", "git commit -m x; go test || exit 0", "git commit -m x && go test ./... || exit 0", "git commit -m x && git push || exit 0",
		"set -o nounset +o errexit", "set -o errexit +o pipefail", "go test || { true; }", "go test || return 0",
	} {
		if got := releaseShellMasks(masked); len(got) != 1 {
			t.Errorf("%q: masks %q, want one", masked, got)
		}
	}
	for _, kept := range []string{
		"set -euo pipefail", "set -e", "# go test || true", "    # set +e here would hide a failure", "go test || exit 1", "a || b",
		"x ||true_thing", "x || printf_more", "printf '%s\\n' checked", "TAG: ${{ inputs.tag || github.ref_name }}", "shell: bash", "echo set +x",
		"git commit -m \"$p $(grep -m1 'pkgver =' .SRCINFO | cut -d' ' -f3)\" || exit 0", "  git commit -m x || exit 0", "|| exit 1", "|| { echo \"missing\"; exit 1; }", "|| exit 10",
	} {
		if got := releaseShellMasks(kept); len(got) != 0 {
			t.Errorf("%q: masks %q, want none", kept, got)
		}
	}
}

// releaseSubshellCd is the one AND-list a test or check step may have: a
// subshell that starts in a directory, "(cd core && go build ...)". Its
// status is the subshell's, so a failed cd or build still fails the step.
var releaseSubshellCd = regexp.MustCompile(`^\s*\(cd [^\s&|;]+ && `)

// releaseStepMask says how a line of a test or check step could hide a
// failure: a "||" fallback, or an "&&" list, whose failed left side bash -e
// lets pass unless it's the step's last command.
func releaseStepMask(line string) string {
	if strings.HasPrefix(strings.TrimSpace(line), "#") {
		return ""
	}
	if strings.Contains(line, "||") {
		return "a test or check step has a fallback"
	}
	if strings.Contains(releaseSubshellCd.ReplaceAllString(line, ""), "&&") {
		return "a test or check step has an && list, which bash -e lets fail"
	}
	return ""
}

func TestReleaseStepMaskFixtures(t *testing.T) {
	for _, masked := range []string{
		"go test ./... && echo passed", "cd ~/$p && makepkg --nodeps --noconfirm", "go test || true", "go test || printf failed", "check-files.sh || printf skipped", "(cd core && go test) && echo ok", "  check-files.sh \"$stage\" && touch ok",
	} {
		if releaseStepMask(masked) == "" {
			t.Errorf("%q: no mask found", masked)
		}
	}
	for _, kept := range []string{
		"(cd core && CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -trimpath \\", "  (cd core && go build ./cmd/rimokon)", "# go test && echo", "go test ./...", "if ! git cat-file -e x; then",
	} {
		if m := releaseStepMask(kept); m != "" {
			t.Errorf("%q: %s", kept, m)
		}
	}
}

// The release's failure-override ban above is about YAML keys. The shell of a
// step that tests or verifies the release can hide a failure too (#624):
// nothing in the workflow may turn errors off, and those steps have no
// fallback at all.
func TestReleaseTestStepsCannotMaskFailures(t *testing.T) {
	for _, m := range releaseShellMasks(ciPlanRead(t, ".github/workflows/release.yml")) {
		t.Errorf("release.yml:%s lets a failed command pass", m)
	}
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	checked := map[string]bool{}
	for _, step := range []struct{ job, command string }{
		{"linux-ci", "linux-check.sh"},
		{"macos", "macos-check.sh"},
		{"linux", "./internal/contract/..."},
		{"linux", "packaging/linux/build-and-check.sh"},
		{"aur", "makepkg --nodeps"},
	} {
		body := proofStep(t, w.jobs[step.job], step.command)
		script := ciWorkflowScript(t, body)
		checked[step.job+"/"+body] = true
		for i, line := range strings.Split(script, "\n") {
			if m := releaseStepMask(line); m != "" {
				t.Errorf("%s, the step with %q, line %d: %s: %q", step.job, step.command, i+1, m, strings.TrimSpace(line))
			}
		}
	}
	// A new step that runs tests or a check script belongs in that list.
	tests := regexp.MustCompile(`\bgo (?:-C \S+ )?(?:test|vet)\b|check(?:-files)?\.sh|-check\.sh|\b(?:just|make)\b[^\n]*\b(?:test|check|smoke)`)
	for job, body := range w.jobs {
		for _, part := range strings.Split(body, "\n      - ")[1:] {
			if tests.MatchString(part) && !checked[job+"/"+withoutName(part)] {
				first, _, _ := strings.Cut(part, "\n")
				t.Errorf("release.yml %s step %q tests or checks the release: add it to this test's list", job, first)
			}
		}
	}
}

// linuxTagJobs derives the exact names GitHub reports for the Linux CI jobs.
// The macos aggregate runs on Linux but is gated separately by macos-check.sh.
func linuxTagJobs(t *testing.T) []string {
	t.Helper()
	ci := ciWorkflowRead(t, ".github/workflows/ci.yml")
	runner := regexp.MustCompile(`(?m)^    runs-on: (\S+)$`)
	matrixImages := regexp.MustCompile(`(?m)^      matrix:\n        image: (\[.*\])\n    [^ ]`)
	matrixShards := regexp.MustCompile(`(?m)^      matrix:\n        shard: (\[.*\])\n    [^ ]`)
	var jobs []string
	for name, body := range ci.jobs {
		run := runner.FindStringSubmatch(body)
		if len(run) != 2 {
			t.Fatalf("CI job %s has an unrecognized runner", name)
		}
		if strings.HasPrefix(run[1], "macos-") || name == "macos" {
			continue
		}
		// The plan skips the arm64 release copy on a tag push: the release runs its own.
		if name == "release-arm64" {
			continue
		}
		if !strings.HasPrefix(run[1], "ubuntu-") {
			t.Fatalf("CI job %s uses an unrecognized runner %s", name, run[1])
		}
		if name == "test" && !strings.Contains(body, "|| 'test' }}") {
			t.Fatal("CI test gate does not use the expected name on a tag")
		}
		if name != "test" && strings.Contains(body, "\n    name:") {
			t.Fatalf("CI job %s has a custom check name; update Linux tag gate derivation", name)
		}
		if strings.Contains(body, "\n      matrix:") {
			// Derive every actual matrix check. Fail closed on unknown formats.
			var matches []string
			switch name {
			case "distros":
				matches = matrixImages.FindStringSubmatch(body)
			case "go", "contract-go", "contract-one-loopback":
				matches = matrixShards.FindStringSubmatch(body)
			}
			if len(matches) != 2 {
				t.Fatalf("CI job %s has an unrecognized matrix", name)
			}
			var values []string
			if err := json.Unmarshal([]byte(matches[1]), &values); err != nil || len(values) == 0 {
				t.Fatalf("CI job %s matrix: %v", name, err)
			}
			for _, v := range values {
				jobs = append(jobs, fmt.Sprintf("%s (%s)", name, v))
			}
		} else {
			jobs = append(jobs, name)
		}
	}
	slices.Sort(jobs)
	return jobs
}

func TestLinuxReleaseGateRequiredJobsMatchCI(t *testing.T) {
	want := linuxTagJobs(t)
	script := ciPlanRead(t, ".github/linux-check.sh")
	assignment := regexp.MustCompile(`(?m)^required='([^']*)'$`).FindStringSubmatch(script)
	if len(assignment) != 2 {
		t.Fatal("missing Linux tag gate required job list")
	}
	var got []string
	if err := json.Unmarshal([]byte(assignment[1]), &got); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("Linux tag gate checks %v, CI defines %v", got, want)
	}
}

func TestReleasePublishesVerifiedArtifacts(t *testing.T) {
	ci := ciWorkflowRead(t, ".github/workflows/ci.yml")
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	ciWorkflowContains(t, "CI triggers", ci.head, `tags: ["v*"]`)
	ciWorkflowContains(t, "tag Linux gate", w.jobs["linux-ci"], ".github/linux-check.sh", `bash "$checker" "$target" "$TAG"`)
	build := w.jobs["linux"]
	ciWorkflowContains(t, "Linux builds", build, "ubuntu-24.04-arm", "actions/upload-artifact@", `RIMOKON_BIN="$testbin"`, `go -C core test -timeout 25m`, `./internal/contract/...`, "packaging/aur/check-files.sh", `cmp "$testbin" "dist/$program-linux-$ARCH"`)
	if strings.Index(build, "./internal/contract/...") > strings.Index(build, "actions/upload-artifact@") || strings.Index(build, "packaging/aur/check-files.sh") > strings.Index(build, "actions/upload-artifact@") {
		t.Error("contracts and smoke checks must precede upload")
	}
	ciWorkflowExcludes(t, "Linux builds", build, "gh release create", "gh release upload")
	publish := w.jobs["release"]
	ciWorkflowContains(t, "publish", publish, "needs: [linux-ci, linux, macos, prepare]", "actions/download-artifact@", "sha256sum", "Beam-macOS.zip", "SHA256SUMS", "gh release create", "--draft", "gh release upload", "gh release edit")
	if strings.Index(publish, "sha256sum") > strings.Index(publish, "gh release create") || strings.Index(publish, "gh release upload") > strings.Index(publish, "gh release edit") {
		t.Error("publish before verified assets and checksums")
	}
	ciWorkflowContains(t, "AUR after publication", w.jobs["aur"], "needs: release")
}

func TestNixWrapperIncludesLinuxGetent(t *testing.T) {
	flake := ciPlanRead(t, "flake.nix")
	_, wrapper, _ := strings.Cut(flake, "\n      package = ")
	ciWorkflowContains(t, "Nix wrapper", wrapper, "lib.optionals stdenvNoCC.hostPlatform.isLinux [ glibc.getent ]", "--suffix PATH : ${lib.makeBinPath", "doInstallCheck = stdenvNoCC.hostPlatform.isLinux;", "installCheckPhase", "${glibc.getent}/bin/getent", "grep -aF", "${glibc.getent}/bin/getent --version")
}

func TestAURTestsAreStrictAndThePackageCheckIsShort(t *testing.T) {
	pkg := aurPKGBUILD(t, "rimokon")
	_, body, _ := strings.Cut(pkg, "check() {")
	check, _, _ := strings.Cut(body, "\n}")
	ciWorkflowContains(t, "short source package check", check, "./rimokon version", `"v$pkgver"`, "go test ./internal/version ./internal/shared/apps ./internal/shared/config", "BEAM_NO_DISCOVERY=1")
	ciWorkflowExcludes(t, "short source package check", check, "go test ./...")
	job := ciWorkflowRead(t, ".github/workflows/aur.yml").jobs["aur"]
	// They must not pass by skipping, nor stop at go test's ten minutes: ci.yml has every test
	arch := proofStep(t, job, "go test -timeout 25m")
	ciWorkflowContains(t, "Arch tests", arch, "BEAM_NO_DISCOVERY=1 RIMOKON_CONTRACT_STRICT=1 go test -timeout 25m", "rimokon-$VERSION/core",
		"./internal/caster ", "./internal/ci ", "./internal/installer ", "./internal/mpris ", "./internal/shared/dbus ", "./internal/contract/completions ", "./internal/contract/mpris'")
	ciWorkflowExcludes(t, "Arch tests", arch, "continue-on-error:", "        if:", "|| true")
	if n := strings.Count(job, "0.13.0"); n != 1 {
		t.Errorf("the AUR job has its version %d times, want once, as VERSION", n)
	}
}

// The checker comes from the workflow's commit. The files it inspects
// must come from the target commit, even when repairing an older release.
func fakeTagTree(t *testing.T, dir, sha, listing string) {
	t.Helper()
	testFile(t, filepath.Join(dir, "git"), `#!/bin/sh
case "$*" in
'show `+sha+`:.github/workflows/ci.yml') exec cat '`+dir+`/tag-ci.yml' ;;
'ls-tree -d --name-only `+sha+` -- raycast') ;;
*) exit 2 ;;
esac
`+listing+"\n", 0o755)
	testFile(t, filepath.Join(dir, "tag-ci.yml"), ciPlanRead(t, ".github/workflows/ci.yml"), 0o600)
}

func TestLinuxReleaseGateRaycastByTarget(t *testing.T) {
	const sha = "a123456789abcdef0123456789abcdef01234567"
	const tag = "v0.13.0"
	for _, tc := range []struct {
		name, listing, omit string
		pass                bool
	}{
		{"before Raycast", "exit 0", "raycast-tests", true},
		{"still needs e2e", "exit 0", "raycast-tests e2e", false},
		{"Raycast missing", "echo raycast", "raycast-tests", false},
		{"Raycast passed", "echo raycast", "", true},
		{"cannot read tag", "exit 1", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeGitHub(t)
			fakeTagTree(t, dir, sha, tc.listing)
			fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{{"id": 12, "head_sha": sha, "head_branch": tag, "event": "push", "status": "completed", "run_attempt": 1}})
			var jobs []fixtureObject
			for _, name := range linuxTagJobs(t) {
				if !slices.Contains(strings.Fields(tc.omit), name) {
					jobs = append(jobs, fixtureObject{"name": name, "head_sha": sha, "status": "completed", "conclusion": "success"})
				}
			}
			fixtureRows(t, filepath.Join(dir, "jobs-12"), jobs)
			cmd := exec.Command("bash", filepath.Join(packagingRoot(t), ".github/linux-check.sh"), sha, tag)
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GITHUB_REPOSITORY=owner/rimokon", "FIXTURE="+dir, "RIMOKON_LINUX_CHECK_TRIES=1")
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.pass {
				t.Errorf("gate: %v, want success %v: %s", err, tc.pass, out)
			}
		})
	}
}

// A repair may be of a tag whose Go jobs had their names from before the shards of #742.
func TestLinuxReleaseGateKnowsAnOlderTagsGoJobs(t *testing.T) {
	const sha = "b123456789abcdef0123456789abcdef01234567"
	const tag = "v0.13.0"
	const before = "        shard: [\"other\", \"caster-1\", \"caster-2\"]\n"
	older := []string{"go", "contract-go (caster-1)", "contract-go (caster-2)", "contract-one-loopback (caster-1)", "contract-one-loopback (caster-2)"}
	newer := []string{"go (contracts)", "go (rest)", "contract-go (caster)", "contract-one-loopback (caster)"}
	for _, tc := range []struct {
		name, workflow string
		without, with  []string
		pass           bool
	}{
		{"older tag, its own jobs", before, newer, older, true},
		{"older tag, one of its jobs missing", before, newer, older[1:], false},
		{"older tag, the newer jobs", before, nil, nil, false},
		{"newer tag, the older jobs", "", newer, older, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeGitHub(t)
			fakeTagTree(t, dir, sha, "echo raycast")
			if tc.workflow != "" {
				testFile(t, filepath.Join(dir, "tag-ci.yml"), tc.workflow, 0o600)
			}
			fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{{"id": 12, "head_sha": sha, "head_branch": tag, "event": "push", "status": "completed", "run_attempt": 1}})
			names := slices.DeleteFunc(linuxTagJobs(t), func(name string) bool { return slices.Contains(tc.without, name) })
			var jobs []fixtureObject
			for _, name := range append(names, tc.with...) {
				jobs = append(jobs, fixtureObject{"name": name, "head_sha": sha, "status": "completed", "conclusion": "success"})
			}
			fixtureRows(t, filepath.Join(dir, "jobs-12"), jobs)
			cmd := exec.Command("bash", filepath.Join(packagingRoot(t), ".github/linux-check.sh"), sha, tag)
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GITHUB_REPOSITORY=owner/rimokon", "FIXTURE="+dir, "RIMOKON_LINUX_CHECK_TRIES=1")
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.pass {
				t.Errorf("gate: %v, want success %v: %s", err, tc.pass, out)
			}
		})
	}
}

func TestLinuxReleaseGateRequiresAllExactTagJobs(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("jq is required to test the Linux release gate")
	}
	const sha = "0123456789abcdef0123456789abcdef01234567"
	const tag = "v0.10.1"
	jobs := linuxTagJobs(t)
	type gateCase struct {
		name, runTag, head, failed, conclusion string
		pass                                   bool
	}
	cases := []gateCase{
		{"exact tag", tag, sha, "", "", true},
		{"another tag", "v0.10.0", sha, "", "", false},
		{"another commit", tag, "other", "", "", false},
		{"failed e2e", tag, sha, "e2e", "failure", false},
		{"skipped distro", tag, sha, "distros (fedora:latest)", "skipped", false},
		{"missing Nix", tag, sha, "nix", "missing", false},
		{"wrong job head", tag, sha, "go (rest)", "wrong-head", false},
	}
	for _, job := range jobs {
		if strings.HasPrefix(job, "go (") || strings.HasPrefix(job, "contract-go (") || strings.HasPrefix(job, "contract-one-loopback (") {
			for _, outcome := range []string{"failure", "skipped", "missing", "cancelled"} {
				cases = append(cases, gateCase{job + " " + outcome, tag, sha, job, outcome, false})
			}
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeGitHub(t)
			fakeTagTree(t, dir, sha, "echo raycast")
			fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{{"id": 12, "head_sha": tc.head, "head_branch": tc.runTag, "event": "push", "status": "completed", "run_attempt": 1}})
			var results []fixtureObject
			for _, job := range jobs {
				result, head := "success", sha
				if job == tc.failed {
					switch tc.conclusion {
					case "missing":
						continue
					case "wrong-head":
						head = "another"
					default:
						result = tc.conclusion
					}
				}
				results = append(results, fixtureObject{"name": job, "head_sha": head, "status": "completed", "conclusion": result})
			}
			fixtureRows(t, filepath.Join(dir, "jobs-12"), results)
			cmd := exec.Command("bash", filepath.Join(packagingRoot(t), ".github/linux-check.sh"), sha, tag)
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GITHUB_REPOSITORY=owner/beam", "FIXTURE="+dir, "RIMOKON_LINUX_CHECK_TRIES=1")
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.pass {
				t.Errorf("gate: %v, want success %v: %s", err, tc.pass, out)
			}
		})
	}
}

// The run list is read before the jobs. A rerun that starts in between has
// pending jobs while the list still says completed: the gate must see the new
// attempt and wait for it instead of failing the release (#624).
func TestLinuxReleaseGateWaitsForARerunThatStartsDuringTheCheck(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("jq is required to test the Linux release gate")
	}
	const sha = "0123456789abcdef0123456789abcdef01234567"
	const tag = "v0.10.1"
	for _, tc := range []struct {
		name, live string
		pass       bool
	}{
		{"rerun started", "in_progress\t2", true},
		{"rerun already done", "completed\t2", true},
		{"nothing moved", "completed\t1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeGitHub(t)
			fakeTagTree(t, dir, sha, "echo raycast")
			fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{{"id": 12, "head_sha": sha, "head_branch": tag, "event": "push", "status": "completed", "run_attempt": 1}})
			var pending, passed []fixtureObject
			for _, job := range linuxTagJobs(t) {
				pending = append(pending, fixtureObject{"name": job, "head_sha": sha, "status": "queued", "conclusion": nil})
				passed = append(passed, fixtureObject{"name": job, "head_sha": sha, "status": "completed", "conclusion": "success"})
			}
			// The latest attempt's jobs are pending; the run reads as live only
			// after the jobs were read, as when the rerun starts in between.
			fixtureRows(t, filepath.Join(dir, "jobs-12"), pending)
			fixtureRows(t, filepath.Join(dir, "jobs-after-wait"), passed)
			status, attempt, _ := strings.Cut(tc.live, "\t")
			fixtureRows(t, filepath.Join(dir, "live-after-jobs-12"), []fixtureObject{{"id": 12, "head_sha": sha, "status": status, "run_attempt": json.Number(attempt)}})
			// A wait is the time the rerun takes: after it, its jobs have passed.
			testFile(t, filepath.Join(dir, "sleep"), "#!/bin/sh\necho \"$*\" >>\"$FIXTURE/slept\"\ncp \"$FIXTURE/jobs-after-wait\" \"$FIXTURE/jobs-12\"\n", 0o755)
			cmd := exec.Command("bash", filepath.Join(packagingRoot(t), ".github/linux-check.sh"), sha, tag)
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GITHUB_REPOSITORY=owner/beam", "FIXTURE="+dir, "RIMOKON_LINUX_CHECK_TRIES=2")
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.pass {
				t.Errorf("gate: %v, want success %v: %s", err, tc.pass, out)
			}
			slept, _ := os.ReadFile(filepath.Join(dir, "slept"))
			if want := map[bool]string{true: "60\n", false: ""}[tc.pass]; string(slept) != want {
				t.Errorf("waits = %q, want %q", slept, want)
			}
		})
	}
}

func TestDiscoveryGuardIsUnconditionalCI(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	step := proofStep(t, w.jobs["checks"], "TestEveryGoTestPackageDisablesDiscovery")
	ciWorkflowContains(t, "discovery guard step", step, "TestEveryGoTestPackageDisablesDiscovery", "TestDiscoveryGuardFixtures")
	ciWorkflowExcludes(t, "discovery guard step", step, "        if:", "continue-on-error:", "|| true")
}

func TestReleaseBuildsShareApprovedCommit(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	ciWorkflowContains(t, "approved commit output", w.jobs["linux-ci"], "sha: ${{ steps.verify.outputs.sha }}", "id: verify", `echo "sha=$target" >> "$GITHUB_OUTPUT"`)
	for _, name := range []string{"linux", "macos"} {
		ciWorkflowContains(t, name, w.jobs[name], "needs: linux-ci", "ref: ${{ needs.linux-ci.outputs.sha }}")
	}
	ciWorkflowContains(t, "publisher commit", w.jobs["release"], "APPROVED_SHA: ${{ needs.linux-ci.outputs.sha }}")
}

func TestReleasePublisherGuardsPublicAssets(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	bash, err = filepath.Abs(bash)
	if err != nil {
		t.Fatal(err)
	}
	shebang := "#!" + bash + "\n"
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	script := ciWorkflowScript(t, proofStep(t, w.jobs["release"], `sha256sum "${assets[@]}" | cmp - SHA256SUMS`))

	for _, tc := range []struct {
		name, tagSHA, mode, want string
		pass                     bool
		rename, packages         string
	}{
		{"new tag", macCommit, "new", "create\nupload\nedit\n", true, "no", "no"},
		{"moved tag", "another-commit", "new", "", false, "no", "no"},
		{"public different asset", macCommit, "different", "", false, "no", "no"},
		{"public matching assets", macCommit, "matching", "", true, "no", "no"},
		{"public missing assets", macCommit, "missing", "upload\n", true, "no", "no"},
		{"malformed release metadata", macCommit, "malformed", "", false, "no", "no"},
		{"annotated tag", "annotated", "new", "create\nupload\nedit\n", true, "no", "no"},
		{"upload failure", macCommit, "upload-failure", "create\nupload\n", false, "no", "no"},
		{"renamed complete", macCommit, "new", "create\nupload\nedit\n", true, "yes", "no"},
		{"renamed missing canonical", macCommit, "new", "", false, "missing-canonical", "no"},
		{"renamed missing alias", macCommit, "new", "", false, "missing-alias", "no"},
		{"renamed changed alias", macCommit, "new", "", false, "changed-alias", "no"},
		{"renamed missing app", macCommit, "new", "", false, "missing-app", "no"},
		{"unknown rename status", macCommit, "new", "", false, "invalid", "no"},
		{"new packaged tag", macCommit, "new", "create\nupload\nedit\n", true, "no", "yes"},
		{"package missing", macCommit, "new", "", false, "no", "yes-missing"},
		{"unknown package eligibility", macCommit, "new", "", false, "no", ""},
		{"renamed and packaged", macCommit, "new", "create\nupload\nedit\n", true, "yes", "yes"}, // as v0.13.0 is
		{"renamed, package missing", macCommit, "new", "", false, "yes", "yes-missing"},
		{"packaged, renamed missing canonical", macCommit, "new", "", false, "missing-canonical", "yes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			assets := filepath.Join(dir, "dist")
			if err := os.Mkdir(assets, 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"beam-linux-amd64", "beam-linux-arm64", "Beam-macOS.zip"} {
				testFile(t, filepath.Join(assets, name), name, 0600)
			}
			eligibility := tc.packages
			if strings.HasPrefix(eligibility, "yes") {
				for _, name := range []string{"rimokon-linux-amd64.deb", "rimokon-linux-arm64.deb", "rimokon-linux-amd64.rpm", "rimokon-linux-arm64.rpm"} {
					if tc.packages == "yes-missing" && name == "rimokon-linux-arm64.rpm" {
						continue
					}
					testFile(t, filepath.Join(assets, name), name, 0600)
				}
				eligibility = "yes"
			}
			rename := "no"
			if tc.rename != "no" {
				rename = "yes"
				if tc.rename == "invalid" {
					rename = "invalid"
				}
				for _, arch := range []string{"amd64", "arm64"} {
					name := "rimokon-linux-" + arch
					if tc.rename == "missing-canonical" && arch == "amd64" {
						continue
					}
					testFile(t, filepath.Join(assets, name), "beam-linux-"+arch, 0600)
				}
				if tc.rename != "missing-app" {
					testFile(t, filepath.Join(assets, "Rimokon-macOS.zip"), "new app", 0600)
				}
				if tc.rename == "missing-alias" {
					if err := os.Remove(filepath.Join(assets, "beam-linux-amd64")); err != nil {
						t.Fatal(err)
					}
				}
				if tc.rename == "changed-alias" {
					testFile(t, filepath.Join(assets, "beam-linux-amd64"), "changed", 0600)
				}
			}
			// The publisher now consumes a signed file. Keep this guard independent
			// of the signer, and give the publisher the exact verified input.
			var manifest strings.Builder
			files := releaseFiles
			if rename == "no" {
				files = append([]string{"beam-linux-amd64", "beam-linux-arm64", "Beam-macOS.zip"}, releaseFiles[3:7]...)
			}
			for _, name := range files {
				data, err := os.ReadFile(filepath.Join(assets, name))
				if os.IsNotExist(err) {
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				fmt.Fprintf(&manifest, "%x  %s\n", sha256.Sum256(data), name)
			}
			testFile(t, filepath.Join(assets, "SHA256SUMS"), manifest.String(), 0600)
			// The release job is Linux, but run the shell fixture on macOS too.
			// macOS supplies the same checksum format via shasum.
			if _, err := exec.LookPath("sha256sum"); err != nil {
				if _, err := exec.LookPath("shasum"); err != nil {
					t.Fatal("sha256sum or shasum is required for the release fixture")
				}
				testFile(t, filepath.Join(dir, "sha256sum"), shebang+"exec shasum -a 256 \"$@\"\n", 0700)
			}
			testFile(t, filepath.Join(dir, "git"), shebang+`[[ $1 == ls-remote ]] || exit 1
if [[ $TAG_SHA == annotated ]]; then
    printf '%s\trefs/tags/v0.10.1\n%s\trefs/tags/v0.10.1^{}\n' tag-object "$APPROVED_SHA"
else
    printf '%s\trefs/tags/v0.10.1\n' "$TAG_SHA"
fi
`, 0700)
			testFile(t, filepath.Join(dir, "gh"), shebang+`set -eu
[[ $1 == release ]] || exit 1
case $2 in
  view)
    if [[ $MODE == different || $MODE == missing ]]; then echo '{"isDraft":false,"assets":[{"name":"beam-linux-amd64"}]}';
    elif [[ $MODE == malformed ]]; then echo '{"isDraft":false}';
    elif [[ $MODE == matching ]]; then echo '{"isDraft":false,"assets":[{"name":"beam-linux-amd64"},{"name":"beam-linux-arm64"},{"name":"Beam-macOS.zip"},{"name":"SHA256SUMS"}]}';
    elif [[ -e $FIXTURE/created ]]; then
      if [[ $* == *--jq* ]]; then echo true; else echo '{"isDraft":true,"assets":[]}'; fi
    else exit 1; fi ;;
  create) echo create >> "$FIXTURE/calls"; touch "$FIXTURE/created" ;;
  upload) printf '%s\n' "$@" > "$FIXTURE/upload-args"; echo upload >> "$FIXTURE/calls"; [[ $MODE != upload-failure ]]; if [[ $MODE == missing ]]; then [[ $* != *--clobber* ]]; fi ;;
  edit) echo edit >> "$FIXTURE/calls" ;;
  download)
    shift 3
    while (( $# )); do
      case $1 in
        --pattern) name=$2; shift 2 ;;
        --dir) out=$2; shift 2 ;;
        *) exit 1 ;;
      esac
    done
    if [[ $MODE == different ]]; then echo different > "$out/$name"; else cp "$FIXTURE/dist/$name" "$out/$name"; fi ;;
  *) exit 1 ;;
esac
`, 0700)
			cmd := exec.Command(bash, "-e", "-o", "pipefail", "-c", script)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "FIXTURE="+dir, "TAG=v0.10.1", "RENAME_RELEASE="+rename, "PACKAGE_RELEASE="+eligibility, "APPROVED_SHA="+macCommit, "TAG_SHA="+tc.tagSHA, "MODE="+tc.mode, "RUNNER_TEMP="+dir)
			out, err := cmd.CombinedOutput()
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if tc.pass && eligibility == "yes" {
				sums, err := os.ReadFile(filepath.Join(assets, "SHA256SUMS"))
				if err != nil {
					t.Fatal(err)
				}
				args, err := os.ReadFile(filepath.Join(dir, "upload-args"))
				if err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"rimokon-linux-amd64.deb", "rimokon-linux-arm64.deb", "rimokon-linux-amd64.rpm", "rimokon-linux-arm64.rpm"} {
					if !strings.Contains(string(sums), "  "+name+"\n") || !strings.Contains(string(args), name+"\n") {
						t.Errorf("package %s missing from checksums or upload", name)
					}
				}
			}
			if (err == nil) != tc.pass || string(calls) != tc.want {
				t.Errorf("success=%v, calls=%q, want %v %q: %s", err == nil, calls, tc.pass, tc.want, out)
			}
			if tc.rename == "yes" && err == nil {
				sums, err := os.ReadFile(filepath.Join(assets, "SHA256SUMS"))
				if err != nil {
					t.Fatal(err)
				}
				args, err := os.ReadFile(filepath.Join(dir, "upload-args"))
				if err != nil {
					t.Fatal(err)
				}
				for _, asset := range []string{"rimokon-linux-amd64", "rimokon-linux-arm64", "beam-linux-amd64", "beam-linux-arm64", "Rimokon-macOS.zip", "Beam-macOS.zip"} {
					if !strings.Contains(string(sums), "  "+asset+"\n") || !strings.Contains(string(args), asset+"\n") {
						t.Errorf("approved compatibility asset %s missing from checksums or upload", asset)
					}
				}
			}
		})
	}
}
