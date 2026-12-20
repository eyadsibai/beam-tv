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
	ciWorkflowContains(t, "Nix wrapper", wrapper, "lib.optionals stdenvNoCC.hostPlatform.isLinux [ glibc.getent ]", "--suffix PATH : ${lib.makeBinPath", "doInstallCheck = stdenvNoCC.hostPlatform.isLinux;", "installCheckPhase", "${glibc.getent}/bin/getent", "grep -aF")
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
	script := ciWorkflowScript(t, proofStep(t, w.jobs["release"], "Publish verified release assets"))
	for _, tc := range []struct {
		name, tagSHA, mode, want string
		pass                     bool
	}{
		{"new tag", macCommit, "new", "create\nupload\nedit\n", true},
		{"moved tag", "another-commit", "new", "", false},
		{"public different asset", macCommit, "different", "", false},
		{"public matching assets", macCommit, "matching", "", true},
		{"public missing assets", macCommit, "missing", "upload\n", true},
		{"malformed release metadata", macCommit, "malformed", "", false},
		{"annotated tag", "annotated", "new", "create\nupload\nedit\n", true},
		{"upload failure", macCommit, "upload-failure", "create\nupload\n", false},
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
  upload) echo upload >> "$FIXTURE/calls"; [[ $MODE != upload-failure ]]; if [[ $MODE == missing ]]; then [[ $* != *--clobber* ]]; fi ;;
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
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "FIXTURE="+dir, "TAG=v0.10.1", "APPROVED_SHA="+macCommit, "TAG_SHA="+tc.tagSHA, "MODE="+tc.mode, "RUNNER_TEMP="+dir)
			out, err := cmd.CombinedOutput()
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if (err == nil) != tc.pass || string(calls) != tc.want {
				t.Errorf("success=%v, calls=%q, want %v %q: %s", err == nil, calls, tc.pass, tc.want, out)
			}
		})
	}
}
