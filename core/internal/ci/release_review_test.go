package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Both AUR packages consume the source tree (including the full Go suite and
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
	versionPattern := regexp.MustCompile(`(?m)^\s+go-version:\s*['"]?([0-9]+\.[0-9]+\.[0-9]+)['"]?\s*(?:#.*)?$`)
	var version string
	for _, path := range []string{".github/workflows/ci.yml", ".github/workflows/release.yml", ".github/workflows/emulators.yml", ".github/workflows/android-tv-emulator.yml", ".github/workflows/installer.yml"} {
		text := ciPlanRead(t, path)
		matches := versionPattern.FindAllStringSubmatch(text, -1)
		if len(matches) != strings.Count(text, "uses: actions/setup-go@") {
			t.Errorf("%s: %d exact Go pins for %d setup-go steps", path, len(matches), strings.Count(text, "uses: actions/setup-go@"))
		}
		for _, match := range matches {
			if version == "" {
				version = match[1]
			} else if match[1] != version {
				t.Errorf("%s uses Go %s, expected %s", path, match[1], version)
			}
		}
	}
}

func TestReleasePublishesVerifiedArtifacts(t *testing.T) {
	ci := ciWorkflowRead(t, ".github/workflows/ci.yml")
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	ciWorkflowContains(t, "CI triggers", ci.head, `tags: ["v*"]`)
	ciWorkflowContains(t, "tag Linux gate", w.jobs["linux-ci"], ".github/linux-check.sh", `bash "$checker" "$target" "$TAG"`)
	build := w.jobs["linux"]
	ciWorkflowContains(t, "Linux builds", build, "ubuntu-24.04-arm", "actions/upload-artifact@", `BEAM_BIN="$testbin"`, `go -C core test -timeout 25m`, `./internal/contract/...`, "packaging/aur/check-files.sh", `cmp "$testbin" "dist/$program-linux-$ARCH"`)
	if strings.Index(build, "./internal/contract/...") > strings.Index(build, "actions/upload-artifact@") || strings.Index(build, "packaging/aur/check-files.sh") > strings.Index(build, "actions/upload-artifact@") {
		t.Error("contracts and smoke checks must precede upload")
	}
	ciWorkflowExcludes(t, "Linux builds", build, "gh release create", "gh release upload")
	publish := w.jobs["release"]
	ciWorkflowContains(t, "publish", publish, "needs: [linux-ci, linux, macos]", "actions/download-artifact@", "sha256sum", "Beam-macOS.zip", "SHA256SUMS", "gh release create", "--draft", "gh release upload", "gh release edit")
	if strings.Index(publish, "sha256sum") > strings.Index(publish, "gh release create") || strings.Index(publish, "gh release upload") > strings.Index(publish, "gh release edit") {
		t.Error("publish before verified assets and checksums")
	}
	ciWorkflowContains(t, "AUR after publication", w.jobs["aur"], "needs: release")
}

func TestNixWrapperIncludesLinuxGetent(t *testing.T) {
	flake := ciPlanRead(t, "flake.nix")
	_, wrapper, _ := strings.Cut(flake, "\n      package = ")
	ciWorkflowContains(t, "Nix wrapper", wrapper, "lib.optionals stdenvNoCC.hostPlatform.isLinux [ glibc.bin ]", "--suffix PATH : ${lib.makeBinPath", "doInstallCheck = stdenvNoCC.hostPlatform.isLinux;", "installCheckPhase", "${glibc.bin}/bin/getent", "grep -aF")
}

func TestAURCheckCommentMatchesNativeSuite(t *testing.T) {
	pkg := aurPKGBUILD(t, "beam-tv")
	_, body, _ := strings.Cut(pkg, "check() {")
	check, _, _ := strings.Cut(body, "\n}")
	ciWorkflowContains(t, "source package check", check, "BEAM_NO_DISCOVERY=1 go test ./...")
	ciWorkflowExcludes(t, "source package check", check, "isn't repeated here")
}

func TestLinuxReleaseGateRequiresAllExactTagJobs(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("jq is required to test the Linux release gate")
	}
	const sha = "0123456789abcdef0123456789abcdef01234567"
	const tag = "v0.10.1"
	jobs := []string{"plan", "checks", "go", "contract-go", "contract-one-loopback", "e2e", "distros (ubuntu:24.04)", "distros (debian:stable)", "distros (fedora:latest)", "nix", "test"}
	for _, tc := range []struct {
		name, runTag, head, failed, conclusion string
		pass                                   bool
	}{
		{"exact tag", tag, sha, "", "", true},
		{"another tag", "v0.10.0", sha, "", "", false},
		{"another commit", tag, "other", "", "", false},
		{"failed e2e", tag, sha, "e2e", "failure", false},
		{"skipped distro", tag, sha, "distros (fedora:latest)", "skipped", false},
		{"missing Nix", tag, sha, "nix", "missing", false},
		{"wrong job head", tag, sha, "go", "wrong-head", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeGitHub(t)
			fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{{"id": 12, "head_sha": tc.head, "head_branch": tc.runTag, "event": "push", "status": "completed"}})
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
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GITHUB_REPOSITORY=owner/beam", "FIXTURE="+dir, "BEAM_LINUX_CHECK_TRIES=1")
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.pass {
				t.Errorf("gate: %v, want success %v: %s", err, tc.pass, out)
			}
		})
	}
}

func TestDiscoveryGuardIsUnconditionalCI(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	step := proofStep(t, w.jobs["checks"], "Go test discovery guard")
	ciWorkflowContains(t, "discovery guard step", step, "TestEveryGoTestPackageDisablesDiscovery", "TestDiscoveryGuardFixtures")
	ciWorkflowExcludes(t, "discovery guard step", step, "        if:", "continue-on-error:", "|| true")
}
