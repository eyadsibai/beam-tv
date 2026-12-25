package ci

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const attestPin = "actions/attest@1e69f48acb82d1966a394da916b4c1698aa569d6"

// The name, builder and order here are independent of the production inventory.
// The compatibility binaries must be byte-for-byte copies of the new ones.
var releaseFiles = []string{
	"rimokon-linux-amd64", "rimokon-linux-arm64", "Beam-macOS.zip",
	"rimokon-linux-amd64.deb", "rimokon-linux-arm64.deb", "rimokon-linux-amd64.rpm", "rimokon-linux-arm64.rpm",
	"beam-linux-amd64", "beam-linux-arm64", "Rimokon-macOS.zip",
}

func TestReleaseProvenancePermissions(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	ciWorkflowContains(t, "release defaults", w.head, "permissions:\n  contents: read")
	ciWorkflowExcludes(t, "release defaults", w.head, "id-token:", "attestations:", "pull_request", "write-all")
	for job, body := range w.jobs {
		for _, grant := range []string{"id-token: write", "attestations: write", "contents: write"} {
			want := job == "prepare"
			if grant == "contents: write" {
				want = job == "release"
			}
			if strings.Contains(body, grant) != want {
				t.Errorf("%s: %s, want %v", job, grant, want)
			}
		}
		if job != "prepare" {
			ciWorkflowExcludes(t, job, body, "id-token:", "attestations: write", "actions/attest@")
		}
	}
	// Check the contract on every PR workflow, including new ones.
	paths, err := filepath.Glob(filepath.Join(packagingRoot(t), ".github/workflows/*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		raw := packagingRead(t, path)
		if filepath.Base(path) == "ci.yml" || strings.Contains(raw, "pull_request") {
			ciWorkflowExcludes(t, filepath.Base(path), raw, "id-token:", "write-all")
		}
	}
	pin := regexp.MustCompile(`^uses: [a-zA-Z0-9./_-]+@[a-f0-9]{40}($| +#)`)
	for _, line := range strings.Split(w.raw, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "- ")
		if strings.HasPrefix(line, "uses: ") && !pin.MatchString(line) {
			t.Errorf("unpinned release action: %s", line)
		}
	}
}

func TestReleaseProvenanceChain(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	prepare, publish := w.jobs["prepare"], w.jobs["release"]
	ciWorkflowContains(t, "tag gate", w.jobs["linux-ci"], "bash .github/release-files.sh identity")
	for _, build := range []struct{ job, gate string }{{"linux", "packaging/linux/build-and-check.sh"}, {"macos", "ditto -c -k"}} {
		body := w.jobs[build.job]
		i := strings.Index(body, "bash .github/release-files.sh inventory")
		if i < 0 || strings.LastIndex(body, build.gate) > i || strings.Index(body, "actions/upload-artifact@") < i {
			t.Errorf("%s: missing digest hand-off between final checks and artifact upload", build.job)
		}
		ciWorkflowContains(t, build.job, body, "outputs:", "steps.inventory.outputs.")
	}
	ciWorkflowContains(t, "isolated signer", prepare, "needs: [linux-ci, linux, macos]", "id-token: write", "attestations: write", "contents: read", "actions: read", "bash .github/release-files.sh prepare", "actions/upload-artifact@", "subject-path: SHA256SUMS")
	ciWorkflowExcludes(t, "isolated signer", prepare, "gh release", "secrets.", "make ", "go build", "go test", "subject-checksums:", "subject-digest:", "merge-multiple: true", "push-to-registry: true")
	ciWorkflowContains(t, "publisher", publish, "needs: [linux-ci, linux, macos, prepare]", "contents: write", "attestations: read", "actions: read", "needs.prepare.outputs.manifest", "bash .github/release-files.sh verify", "gh release create")
	ciWorkflowExcludes(t, "publisher", publish, "merge-multiple: true", "--skip-verification")
	for _, job := range []string{"prepare", "release"} {
		body := w.jobs[job]
		ciWorkflowContains(t, job, body, "needs.linux.outputs.amd64", "needs.linux.outputs.arm64", "needs.macos.outputs.macos", "needs.linux-ci.outputs.sha", "needs.linux-ci.outputs.renamed", "needs.linux-ci.outputs.packages", "pattern: release-*")
		ciWorkflowExcludes(t, job, body, "run-id:", "repository:", "merge-multiple: true")
	}
	for _, job := range []string{"aur", "tap"} {
		ciWorkflowContains(t, job, w.jobs[job], "needs: release")
	}
	before, signing, ok := strings.Cut(prepare, "uses: "+attestPin)
	if !ok || !strings.Contains(before, "release-files.sh prepare") {
		t.Fatal("attests before checking all the builders' inventories")
	}
	want := append(slices.Clone(releaseFiles), "SHA256SUMS")
	steps := strings.Split(signing, "uses: "+attestPin)
	if len(steps) != len(want) {
		t.Fatalf("got %d attestations for %d files", len(steps), len(want))
	}
	for i, step := range steps {
		ciWorkflowContains(t, want[i], step, "subject-path: "+want[i]+"\n")
		if strings.Count(step, "subject-path:") != 1 {
			t.Errorf("ambiguous subject for %s", want[i])
		}
	}
	if strings.Index(publish, "release-files.sh verify") > strings.Index(publish, "gh release create") {
		t.Error("publisher can write before verification")
	}
}

// These methods always use stand-ins. Even a missing guard must not call
// the real git remote, attestation service or release API in a test.
type signingRun struct {
	t    *testing.T
	root string
	env  map[string]string
}

func newSigningRun(t *testing.T) *signingRun {
	t.Helper()
	root := t.TempDir()
	if _, err := os.Stat(filepath.Join(packagingRoot(t), ".github/release-files.sh")); err != nil {
		t.Fatal(err)
	}
	repo := "example/rimokon"
	ref := "refs/tags/v0.14.0"
	r := &signingRun{t, root, map[string]string{
		"HOME": root, "TMPDIR": root, "RUNNER_TEMP": root, "PATH": root + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GITHUB_REPOSITORY": repo, "GITHUB_REF": ref, "GITHUB_SHA": macCommit,
		"GITHUB_WORKFLOW_REF": repo + "/.github/workflows/release.yml@" + ref, "GITHUB_WORKFLOW_SHA": macCommit,
		"TAG": "v0.14.0", "APPROVED_SHA": macCommit, "GH_REPO": repo, "GH_TOKEN": "fixture",
		"PACKAGE_RELEASE": "yes", "RENAME_RELEASE": "yes", "GITHUB_OUTPUT": filepath.Join(root, "outputs"),
	}}
	sh := linuxPackageMockShebang(t)
	if _, err := exec.LookPath("sha256sum"); err != nil {
		testFile(t, r.path("sha256sum"), sh+`exec shasum -a 256 "$@"`, 0700)
	}
	testFile(t, r.path("git"), sh+`set -eu
[[ $1 == ls-remote && $* == *"refs/tags/$TAG"* ]] || exit 7
if [[ ${ANNOTATED:-} ]]; then printf 'outer\trefs/tags/%s\n' "$TAG"; fi
printf '%s\trefs/tags/%s%s\n' "${TAG_SHA:-$APPROVED_SHA}" "$TAG" "${ANNOTATED:-}"
`, 0700)
	testFile(t, r.path("gh"), sh+`set -eu
[[ $1 == attestation && $2 == verify ]] || exit 8
file=${3##*/}
echo "$file" >> "$HOME/verifications"
if [[ -z "${DOWNLOAD:-}" ]]; then
  [[ $* == *"--source-digest $APPROVED_SHA"* && $* == *"--signer-digest $APPROVED_SHA"* &&
     $* == *"--format json"* ]] || exit 9
fi
[[ $* == *"--repo $GITHUB_REPOSITORY"* &&
   $* == *"--cert-identity https://github.com/$GITHUB_REPOSITORY/.github/workflows/release.yml@$GITHUB_REF"* &&
   $* == *"--cert-oidc-issuer https://token.actions.githubusercontent.com"* &&
   $* == *"--source-ref $GITHUB_REF"* && $* == *"--predicate-type https://slsa.dev/provenance/v1"* &&
   $* == *"--deny-self-hosted-runners"* ]] || exit 9
line=$(cat "$HOME/signed/$file")
if [[ $file == "${BAD_FILE:-}" ]]; then
 case "$FAULT" in
    missing) exit 1 ;;
    subject) line="${line%% *}  beam-linux-arm64" ;;
    hash) line="bad  $file" ;;
    empty) echo '[]'; exit 0 ;;
    failed) echo "$file" >> "$HOME/failed";;
    *) exit 7 ;;
 esac
fi
jq -cn --arg name "${line#*  }" --arg sha "${line%% *}" '[{verificationResult:{statement:{subject:[{name:$name,digest:{sha256:$sha}}]}}}]'
[[ $file != "${BAD_FILE:-}" || $FAULT != failed ]]
`, 0700)
	testFile(t, r.path("release-files.sh"), ciPlanRead(t, ".github/release-files.sh"), 0700)
	return r
}

func (r *signingRun) path(names ...string) string {
	return filepath.Join(r.root, filepath.Join(names...))
}

func (r *signingRun) run(pass bool, args ...string) {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "bash", append([]string{"release-files.sh"}, args...)...)
	cmd.Dir = r.root
	for k, v := range r.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if (err == nil) != pass {
		r.t.Fatalf("release-files %q: %v (want success %t): %s", args, err, pass, out)
	}
}

func TestReleaseProvenanceTag(t *testing.T) {
	for _, tc := range []struct {
		name, key, value string
		pass             bool
	}{
		{"lightweight", "", "", true}, {"annotated", "ANNOTATED", "^{}", true},
		{"moved", "TAG_SHA", strings.Repeat("b", 40), false},
		{"workflow commit", "GITHUB_WORKFLOW_SHA", strings.Repeat("b", 40), false},
		{"tag commit", "GITHUB_SHA", strings.Repeat("b", 40), false},
		{"other workflow", "GITHUB_WORKFLOW_REF", "example/rimokon/.github/workflows/proof.yml@refs/tags/v0.14.0", false},
		{"other repository", "GITHUB_WORKFLOW_REF", "other/rimokon/.github/workflows/release.yml@refs/tags/v0.14.0", false},
		{"main dispatch", "GITHUB_REF", "refs/heads/main", false}, {"other tag", "GITHUB_REF", "refs/tags/v0.14.1", false},
		{"older", "TAG", "v0.13.0", false}, {"first prerelease", "TAG", "v0.14.0-rc.1", false}, {"following", "TAG", "v1.0.1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSigningRun(t)
			if tc.key != "" {
				r.env[tc.key] = tc.value
			}
			if tc.key == "TAG" {
				r.env["GITHUB_REF"] = "refs/tags/" + tc.value
				r.env["GITHUB_WORKFLOW_REF"] = r.env["GITHUB_REPOSITORY"] + "/.github/workflows/release.yml@" + r.env["GITHUB_REF"]
			}
			r.run(tc.pass, "identity")
		})
	}
}

func (r *signingRun) builds() string {
	r.t.Helper()
	var sums strings.Builder
	for _, group := range []string{"amd64", "arm64", "macos"} {
		name := "release-linux-" + group
		if group == "macos" {
			name = "release-macos"
		}
		dir := r.path("incoming", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			r.t.Fatal(err)
		}
		for _, f := range releaseFiles {
			if strings.Contains(strings.ToLower(f), group) {
				data := strings.TrimPrefix(f, "beam-linux-")
				if strings.HasPrefix(f, "rimokon-linux-") {
					data = strings.TrimPrefix(f, "rimokon-linux-")
				}
				testFile(r.t, filepath.Join(dir, f), data, 0600)
			}
		}
		r.run(true, "inventory", group, dir)
		raw, err := os.ReadFile(r.env["GITHUB_OUTPUT"])
		if err != nil {
			r.t.Fatal(err)
		}
		key, val, _ := strings.Cut(strings.TrimSuffix(string(raw), "\n"), "=")
		if key != group || val == "" || strings.Contains(val, "\n") {
			r.t.Fatalf("missing builder output %s", group)
		}
		r.env[strings.ToUpper(group)] = val
		if err := os.Remove(r.env["GITHUB_OUTPUT"]); err != nil {
			r.t.Fatal(err)
		}
	}
	if err := os.Mkdir(r.path("signed"), 0700); err != nil {
		r.t.Fatal(err)
	}
	for _, file := range releaseFiles {
		group := "macos"
		if strings.Contains(file, "amd64") {
			group = "linux-amd64"
		} else if strings.Contains(file, "arm64") {
			group = "linux-arm64"
		}
		data, err := os.ReadFile(r.path("incoming", "release-"+group, file))
		if err != nil {
			r.t.Fatal(err)
		}
		line := fmt.Sprintf("%x  %s", sha256.Sum256(data), file)
		fmt.Fprintln(&sums, line)
		testFile(r.t, r.path("signed", file), line, 0600)
	}
	data := sums.String()
	testFile(r.t, r.path("signed", "SHA256SUMS"), fmt.Sprintf("%x  SHA256SUMS", sha256.Sum256([]byte(data))), 0600)
	return data
}

func TestReleaseProvenanceBuildHandoff(t *testing.T) {
	for _, tc := range []string{
		"missing", "empty", "wrong name", "extra", "unexpected artifact", "symlink", "duplicate", "swapped",
		"changed after upload", "changed output", "missing output", "missing package", "package eligibility", "aliases", "main instead of tag", "moved before signing",
	} {
		t.Run(tc, func(t *testing.T) {
			r := newSigningRun(t)
			r.builds()
			dir := r.path("incoming", "release-linux-amd64")
			bin := filepath.Join(dir, releaseFiles[0])
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			switch tc {
			case "missing":
				must(os.Remove(bin))
			case "empty":
				testFile(t, bin, "", 0600)
			case "wrong name":
				must(os.Rename(bin, bin+".txt"))
			case "extra":
				testFile(t, filepath.Join(dir, ".hidden"), "extra", 0600)
			case "unexpected artifact":
				must(os.Mkdir(r.path("incoming", "release-spare"), 0700))
			case "symlink":
				must(os.Rename(bin, r.path("elsewhere")))
				must(os.Symlink(r.path("elsewhere"), bin))
			case "duplicate":
				testFile(t, r.path("incoming", "release-macos", releaseFiles[0]), "amd64", 0600)
			case "swapped":
				r.env["AMD64"], r.env["ARM64"] = r.env["ARM64"], r.env["AMD64"]
			case "changed after upload":
				testFile(t, bin+".deb", "replaced-bytes", 0600)
			case "changed output":
				r.env["AMD64"] += "extra"
			case "missing output":
				delete(r.env, "MACOS")
			case "missing package":
				must(os.Remove(bin + ".rpm"))
			case "package eligibility":
				r.env["PACKAGE_RELEASE"] = "no"
			case "aliases":
				testFile(t, filepath.Join(dir, "beam-linux-amd64"), "not an alias", 0600)
				r.run(true, "inventory", "amd64", dir)
				out, e := os.ReadFile(r.env["GITHUB_OUTPUT"])
				must(e)
				r.env["AMD64"] = strings.TrimPrefix(strings.TrimSpace(string(out)), "amd64=")
			case "main instead of tag":
				r.env["GITHUB_REF"] = "refs/heads/main"
			case "moved before signing":
				r.env["TAG_SHA"] = strings.Repeat("f", 40)
			}
			r.run(false, "prepare")
			if _, err := os.Lstat(r.path("SHA256SUMS")); !os.IsNotExist(err) {
				t.Fatal("made a signing manifest for unapproved files")
			}
		})
	}
}

func TestReleaseProvenanceVerifiesBeforePublish(t *testing.T) {
	for _, tc := range []string{"success", "changed zip", "changed sums", "missing line", "duplicate line", "self hash", "invalid line", "missing sums", "swapped manifest", "wrong signer", "missing", "subject", "hash", "empty", "failed", "unsigned checksums", "moved before publish"} {
		t.Run(tc, func(t *testing.T) {
			r := newSigningRun(t)
			sums := r.builds()
			r.run(true, "prepare")
			file := r.path("SHA256SUMS")
			raw, err := os.ReadFile(file)
			if err != nil || string(raw) != sums {
				t.Fatalf("canonical manifest: %v %q", err, raw)
			}
			// A different runner downloads the manifest without merging it
			// into any of the builders' directories.
			for _, f := range append(slices.Clone(releaseFiles), "SHA256SUMS") {
				if err := os.Remove(r.path(f)); err != nil {
					t.Fatal(err)
				}
			}
			dir := r.path("incoming", "verified")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			first, rest, _ := strings.Cut(sums, "\n")
			switch tc {
			case "changed zip":
				testFile(t, r.path("incoming", "release-macos", "Rimokon-macOS.zip"), "repacked", 0600)
			case "changed sums":
				sums += "\n"
			case "missing line":
				sums = rest
			case "duplicate line":
				sums += first + "\n"
			case "self hash":
				sums += strings.Repeat("0", 64) + "  SHA256SUMS\n"
			case "invalid line":
				sums = strings.Replace(sums, "  ", " ", 1)
			case "missing sums":
				sums = ""
			case "swapped manifest":
				sums = strings.Replace(sums, "rimokon-linux-amd64", "rimokon-linux-arm64", 1)
			case "wrong signer":
				r.env["GITHUB_WORKFLOW_REF"] = "another workflow"
			case "unsigned checksums":
				r.env["BAD_FILE"], r.env["FAULT"] = "SHA256SUMS", "missing"
			case "moved before publish":
				r.env["TAG_SHA"] = strings.Repeat("a", 40)
			case "success":
			default:
				r.env["BAD_FILE"], r.env["FAULT"] = releaseFiles[0], tc
			}
			if sums != "" {
				testFile(t, filepath.Join(dir, "SHA256SUMS"), sums, 0600)
			}
			r.run(tc == "success", "verify")
			if tc == "success" {
				got, err := os.ReadFile(r.path("verifications"))
				if err != nil {
					t.Fatal(err)
				}
				if strings.TrimSpace(string(got)) != strings.Join(append([]string{"SHA256SUMS"}, releaseFiles...), "\n") {
					t.Errorf("verified %q", got)
				}
			}
		})
	}
}

func TestReleaseProvenanceSigningFailureBlocksPublication(t *testing.T) {
	raw := ciPlanRead(t, ".github/workflows/release.yml")
	noOverride := func(text string) bool {
		return !regexp.MustCompile(`(?im)^\s*(?:-\s+)?(?:continue-on-error|if|skip-verify):|(?:always|cancelled|failure)\s*\(`).MatchString(text)
	}
	allowed := func(text string) bool {
		_, part, ok := strings.Cut(text, "\n  prepare:\n")
		sign, release, ok2 := strings.Cut(part, "\n  release:\n")
		pub, _, ok3 := strings.Cut(release, "\n  aur:\n")
		return ok && ok2 && ok3 && strings.Count(sign, attestPin) == 11 && strings.Count(sign, "subject-path: SHA256SUMS\n") == 1 && noOverride(sign) && noOverride(pub) && strings.Contains(pub, "needs: [linux-ci, linux, macos, prepare]")
	}
	if !allowed(raw) {
		t.Fatal("missing or skippable provenance chain")
	}
	for _, plant := range []struct{ from, to string }{
		{attestPin, attestPin + "\n        continue-on-error: true"},
		{"subject-path: SHA256SUMS", "subject-path: rimokon-linux-amd64"},
		{"needs: [linux-ci, linux, macos, prepare]", "needs: [linux-ci, linux, macos]"},
		{"  release:\n", "  release:\n    if: always()\n"},
	} {
		mutant := strings.Replace(raw, plant.from, plant.to, 1)
		if mutant == raw || allowed(mutant) {
			t.Errorf("missed failure override %q", plant.to)
		}
	}
}

func TestReleaseProvenanceDownloadInstructions(t *testing.T) {
	doc := ciPlanRead(t, "docs/install.md")
	_, part, ok := strings.Cut(doc, "## Verify a download")
	if !ok {
		t.Fatal("missing download verification instructions")
	}
	section, _, _ := strings.Cut(part, "\n## ")
	ciWorkflowContains(t, "installer verification", section, "v0.14.0", "gh attestation verify", "SHA256SUMS",
		"eyadsibai/rimokon", ".github/workflows/release.yml@", "--source-ref", "--cert-identity")
	_, block, ok := strings.Cut(section, "```sh\n")
	script, _, end := strings.Cut(block, "```")
	if !ok || !end {
		t.Fatal("missing runnable shell example")
	}
	for _, tc := range []string{"good", "wrong package", "missing line", "missing package attestation", "unsigned manifest"} {
		t.Run(tc, func(t *testing.T) {
			r := newSigningRun(t)
			r.env["DOWNLOAD"] = "yes"
			r.env["GITHUB_REPOSITORY"] = "eyadsibai/rimokon"
			r.env["GITHUB_WORKFLOW_REF"] = r.env["GITHUB_REPOSITORY"] + "/.github/workflows/release.yml@" + r.env["GITHUB_REF"]
			sums := r.builds()
			file := "rimokon-linux-amd64.deb"
			// The example has a tag but does not require an independently known commit.
			if tc == "missing line" {
				sums = strings.ReplaceAll(sums, file, "other.deb")
			}
			testFile(t, r.path("SHA256SUMS"), sums, 0600)
			testFile(t, r.path("signed", "SHA256SUMS"), fmt.Sprintf("%x  SHA256SUMS", sha256.Sum256([]byte(sums))), 0600)
			data, err := os.ReadFile(r.path("incoming", "release-linux-amd64", file))
			if err != nil {
				t.Fatal(err)
			}
			if tc == "wrong package" {
				data = []byte("changed")
			}
			testFile(t, r.path(file), string(data), 0600)
			if tc == "missing package attestation" {
				r.env["BAD_FILE"], r.env["FAULT"] = file, "missing"
			}
			if tc == "unsigned manifest" {
				r.env["BAD_FILE"], r.env["FAULT"] = "SHA256SUMS", "missing"
			}
			testFile(t, r.path("release-files.sh"), script, 0600)
			r.run(tc == "good")
		})
	}
}

// A digest tool can print a valid hash and still fail, for instance on a late
// read error. Bash normally clears errexit inside a command substitution.
func TestReleaseProvenanceReadError(t *testing.T) {
	r := newSigningRun(t)
	r.builds()
	failed := 0
	for _, tool := range []string{"sha256sum", "shasum"} { // either may be the one here
		real, err := exec.LookPath(tool)
		if err != nil {
			continue
		}
		failed++
		// It fails at what it reads from a pipe or a redirect, as inventory gives it. Named files still work.
		testFile(t, r.path(tool), linuxPackageMockShebang(t)+real+` "$@"
[[ $* == *imokon* || $* == *SUMS* ]]
`, 0700)
	}
	if failed == 0 {
		t.Fatal("neither sha256sum nor shasum is here")
	}
	r.run(false, "prepare")
}

func TestReleaseProvenanceSignerInputs(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	sign := w.jobs["prepare"]
	allowed := []string{"bash .github/release-files.sh prepare", `echo "name=verified-sums-$GITHUB_RUN_ATTEMPT" >> "$GITHUB_OUTPUT"`}
	for _, line := range strings.Split(sign, "\n") {
		if run, ok := strings.CutPrefix(strings.TrimSpace(line), "run: "); ok && !slices.Contains(allowed, run) {
			t.Errorf("unexpected signer command %q", run)
		}
	}
	ciWorkflowContains(t, "signer", sign, "persist-credentials: false", "sparse-checkout: .github/release-files.sh", "ref: ${{ github.workflow_sha }}", "path: SHA256SUMS", "if-no-files-found: error")
	for _, part := range strings.Split(sign, "uses: "+attestPin)[1:] {
		ciWorkflowContains(t, "file attestation", part, "push-to-registry: false", "create-storage-record: false")
	}
	ciWorkflowContains(t, "release checks", ciPlanRead(t, ".github/workflows/ci.yml"), ".github/release-files.sh ")
}
