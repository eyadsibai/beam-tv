package ci

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mirrorPush = `git clone "$MIRROR" mirror`

func mirrorStep(t *testing.T, command string) string {
	t.Helper()
	return mirrorScript(t, ciWorkflowRead(t, ".github/workflows/plugin-mirror.yml").jobs["mirror"], command)
}

func mirrorScript(t *testing.T, job, command string) string {
	t.Helper()
	_, body, ok := strings.Cut(proofStep(t, job, command), "        run: |\n")
	if !ok {
		t.Fatalf("missing shell script in the step with %q", command)
	}
	var lines []string
	for _, line := range strings.Split(body, "\n") {
		if line != "" && !strings.HasPrefix(line, "          ") {
			break
		}
		lines = append(lines, strings.TrimPrefix(line, "          "))
	}
	return strings.Join(lines, "\n") + "\n"
}

func TestPluginMirrorWaitsForRelease(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/plugin-mirror.yml")
	ciWorkflowExcludes(t, "mirror triggers", w.head, "\n  push:")
	ciWorkflowContains(t, "mirror triggers", w.head,
		"\n  workflow_run:\n    workflows: [Release]\n    types: [completed]", "\n  workflow_dispatch:")
	job := w.jobs["mirror"]
	ciWorkflowContains(t, "mirror job", job,
		"github.ref == 'refs/heads/main'", "timeout-minutes: 10",
		"github.event.workflow_run.conclusion == 'success'",
		"github.event.workflow_run.event == 'push'",
		"github.event.workflow_run.head_repository.full_name == github.repository",
		"startsWith(github.event.workflow_run.head_branch, 'v')",
		"ref: ${{ steps.verify.outputs.sha }}",
		"test \"$(git rev-parse HEAD)\" = \"$VERIFIED_SHA\"")
	gate, stage, recheck, deploy := strings.Index(job, "id: verify"), strings.Index(job, "id: stage"),
		strings.Index(job, "Recheck release before deployment"), strings.Index(job, "Push the plugin folder")
	if gate < 0 || stage < gate || recheck < stage || deploy < recheck {
		t.Fatal("verify release, stage regular source, recheck tag and release, then deploy")
	}
	if strings.Contains(job[:deploy], "DEPLOY_KEY:") {
		t.Error("deploy key is exposed to the preflight or source staging")
	}
}

func TestPluginMirrorRefusesUnpublishedOrUntrustedRelease(t *testing.T) {
	script := mirrorStep(t, "beam-mirror-assets.XXXXXX")
	const sha = "0123456789012345678901234567890123456789"
	const tagSHA = "1234567890123456789012345678901234567890"
	const repo = "eyadsibai/rimokon"
	const run = `{"conclusion":"success","status":"completed","event":"push","path":".github/workflows/release.yml","head_repository":{"full_name":"eyadsibai/rimokon"},"head_branch":"v1.2.3","head_sha":"` + sha + `"}`
	direct := `{"ref":"refs/tags/v1.2.3","object":{"type":"commit","sha":"` + sha + `"}}`
	annotated := `{"ref":"refs/tags/v1.2.3","object":{"type":"tag","sha":"` + tagSHA + `"}}`
	peeled := `{"object":{"type":"commit","sha":"` + sha + `"}}`
	assets := []map[string]any{}
	var checksums strings.Builder
	for _, name := range []string{"rimokon-linux-amd64", "rimokon-linux-arm64", "Rimokon-macOS.zip"} {
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
		fmt.Fprintf(&checksums, "%s  %s\n", hash, name)
		assets = append(assets, map[string]any{"name": name, "size": 100, "state": "uploaded", "digest": "sha256:" + hash})
	}
	manifest := checksums.String()
	manifestDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))
	assets = append(assets, map[string]any{"name": "SHA256SUMS", "size": len(manifest), "state": "uploaded", "digest": "sha256:" + manifestDigest})
	blob, err := json.Marshal(map[string]any{"tag_name": "v1.2.3", "draft": false, "published_at": "2026-01-01T00:00:00Z", "assets": assets})
	if err != nil {
		t.Fatal(err)
	}
	release := string(blob)
	type fixture struct {
		event, payload, tag, peeledTag, priorRuns, published, manifest, ref string
	}
	withManifest := func(f *fixture, contents string) {
		f.manifest = contents
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte(contents)))
		f.published = strings.ReplaceAll(f.published, manifestDigest, hash)
	}
	line, _, _ := strings.Cut(manifest, "\n")
	duplicateAsset := func(f *fixture, asset map[string]any) {
		var response map[string]any
		if err := json.Unmarshal([]byte(f.published), &response); err != nil {
			t.Fatal(err)
		}
		response["assets"] = append(response["assets"].([]any), asset)
		data, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		f.published = string(data)
	}
	cases := []struct {
		name   string
		change func(*fixture)
		want   bool
	}{
		{"direct tag", func(f *fixture) {}, true},
		{"historical release", func(f *fixture) {
			for _, field := range []*string{&f.payload, &f.tag, &f.priorRuns, &f.published} {
				*field = strings.ReplaceAll(*field, "v1.2.3", "v0.12.0")
			}
			oldNames := strings.NewReplacer("rimokon-linux-amd64", "beam-linux-amd64", "rimokon-linux-arm64", "beam-linux-arm64", "Rimokon-macOS.zip", "Beam-macOS.zip")
			f.published = oldNames.Replace(f.published)
			withManifest(f, oldNames.Replace(manifest))
		}, true},
		{"extra assets", func(f *fixture) {
			withManifest(f, manifest+strings.Repeat("0", 64)+"  beam-linux-amd64\n"+strings.Repeat("1", 64)+"  rimokon-linux-amd64.deb\n")
		}, true},
		{"missing required line", func(f *fixture) { withManifest(f, strings.TrimPrefix(manifest, line+"\n")) }, false},
		{"wrong required digest", func(f *fixture) { withManifest(f, strings.Replace(manifest, line[:64], strings.Repeat("0", 64), 1)) }, false},
		{"duplicate required line", func(f *fixture) { withManifest(f, manifest+line+"\n") }, false},
		{"duplicate required name with wrong digest", func(f *fixture) { withManifest(f, manifest+strings.Repeat("0", 64)+line[64:]+"\n") }, false},
		{"invalid unrelated line", func(f *fixture) { withManifest(f, manifest+"not a checksum\n") }, false},
		{"annotated tag", func(f *fixture) { f.tag = annotated }, true},
		{"manual tag", func(f *fixture) { f.event = "workflow_dispatch"; f.payload = `{"inputs":{"tag":"v1.2.3"}}` }, true},
		{"manual moved tag", func(f *fixture) {
			f.event = "workflow_dispatch"
			f.payload = `{"inputs":{"tag":"v1.2.3"}}`
			f.tag = strings.ReplaceAll(direct, sha, strings.Repeat("1", 40))
		}, false},
		{"manual non-main ref", func(f *fixture) {
			f.event = "workflow_dispatch"
			f.payload = `{"inputs":{"tag":"v1.2.3"}}`
			f.ref = "refs/heads/untrusted"
		}, false},
		{"fork", func(f *fixture) { f.payload = strings.ReplaceAll(f.payload, repo, "other/beam-tv") }, false},
		{"wrong workflow path", func(f *fixture) { f.payload = strings.ReplaceAll(f.payload, "release.yml", "other.yml") }, false},
		{"failed release", func(f *fixture) { f.payload = strings.ReplaceAll(f.payload, "success", "failure") }, false},
		{"non-push", func(f *fixture) { f.payload = strings.ReplaceAll(f.payload, "push", "workflow_dispatch") }, false},
		{"branch", func(f *fixture) { f.payload = strings.ReplaceAll(f.payload, "v1.2.3", "main") }, false},
		{"moved tag", func(f *fixture) { f.tag = strings.ReplaceAll(direct, sha, strings.Repeat("1", 40)) }, false},
		{"same-named branch without tag", func(f *fixture) { f.tag = "" }, false},
		{"draft", func(f *fixture) { f.published = strings.ReplaceAll(release, "false", "true") }, false},
		{"old release", func(f *fixture) { f.published = strings.ReplaceAll(release, "v1.2.3", "v1.2.4") }, false},
		{"duplicate incomplete asset metadata", func(f *fixture) {
			duplicateAsset(f, map[string]any{"name": "rimokon-linux-amd64", "size": 0, "state": "new"})
		}, false},
		{"duplicate uploaded asset metadata", func(f *fixture) {
			duplicateAsset(f, assets[0])
		}, false},
		{"missing digest metadata", func(f *fixture) {
			f.published = strings.ReplaceAll(release, `"digest":`, `"absent":`)
		}, false},
		{"malformed asset size", func(f *fixture) {
			f.published = strings.ReplaceAll(release, `"size":100`, `"size":"100"`)
		}, false},
		{"not uploaded", func(f *fixture) { f.published = strings.ReplaceAll(release, "uploaded", "new") }, false},
		{"missing Mac asset", func(f *fixture) { f.published = strings.ReplaceAll(release, "Rimokon-macOS.zip", "other.zip") }, false},
		{"lookalike asset", func(f *fixture) { f.published = strings.ReplaceAll(release, "SHA256SUMS", "copy-SHA256SUMS-old") }, false},
		{"empty asset", func(f *fixture) { f.published = strings.ReplaceAll(release, "\"size\":100", "\"size\":0") }, false},
		{"missing release", func(f *fixture) { f.published = "" }, false},
		{"manifest changed", func(f *fixture) { f.manifest = strings.ReplaceAll(manifest, "rimokon-linux-amd64", "wrong") }, false},
		{"unmatched manifest hash", func(f *fixture) {
			f.published = strings.ReplaceAll(release, fmt.Sprintf("%x", sha256.Sum256([]byte("rimokon-linux-amd64"))), strings.Repeat("1", 64))
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := fixture{"workflow_run", `{"workflow_run":` + run + `}`, direct, peeled, `{"workflow_runs":[` + run + `]}`, release, manifest, "refs/heads/main"}
			tc.change(&f)
			dir := t.TempDir()
			tools := packagingTools(t, "bash", "jq", "mktemp", "rm", "sort", "cmp", "awk")
			testFile(t, filepath.Join(dir, "event"), f.payload, 0600)
			testFile(t, filepath.Join(dir, "outputs"), "", 0600)
			shell := "#!" + filepath.Join(tools, "bash") + "\nset -eu\n"
			testFile(t, filepath.Join(tools, "gh"), shell+`case "$1:$2" in
  api:repos/eyadsibai/rimokon/git/ref/tags/v1.2.3|api:repos/eyadsibai/rimokon/git/ref/tags/v0.12.0) test -n "$TAG_JSON"; printf '%s\n' "$TAG_JSON" ;;
  api:repos/eyadsibai/rimokon/git/tags/1234567890123456789012345678901234567890) printf '%s\n' "$PEELED" ;;
  api:repos/eyadsibai/rimokon/actions/workflows/release.yml/runs\?*) printf '%s\n' "$PRIOR_RUNS" ;;
  api:repos/eyadsibai/rimokon/releases/latest) test -n "$PUBLISHED"; printf '%s\n' "$PUBLISHED" ;;
  release:download)
    while [[ "$1" != --output ]]; do shift; done
    printf '%s' "$MANIFEST" > "$2" ;;
  *) exit 99 ;;
esac
`, 0700)
			testFile(t, filepath.Join(tools, "sha256sum"), shell+`printf '%s  %s\n' "$MANIFEST_DIGEST" "$1"`, 0700)
			env := []string{"GITHUB_EVENT_NAME=" + f.event, "GITHUB_EVENT_PATH=" + filepath.Join(dir, "event"), "GITHUB_REPOSITORY=" + repo, "GITHUB_REF=" + f.ref,
				"GITHUB_OUTPUT=" + filepath.Join(dir, "outputs"), "RUNNER_TEMP=" + dir, "TAG_JSON=" + f.tag, "PEELED=" + f.peeledTag, "PRIOR_RUNS=" + f.priorRuns,
				"PUBLISHED=" + f.published, "MANIFEST=" + f.manifest, "MANIFEST_DIGEST=" + fmt.Sprintf("%x", sha256.Sum256([]byte(f.manifest)))}
			r := runPackaging(t, dir, tools, env, false, "-e", "-c", script)
			got, err := os.ReadFile(filepath.Join(dir, "outputs"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.want {
				tag := "v1.2.3"
				if tc.name == "historical release" {
					tag = "v0.12.0"
				}
				if r.code != 0 || string(got) != "tag="+tag+"\nsha="+sha+"\n" {
					t.Errorf("verified release was rejected: %+v, %q", r, got)
				}
			} else if r.code == 0 || len(got) != 0 {
				t.Errorf("untrusted release was accepted: %+v, %q", r, got)
			}
		})
	}
}

func TestPluginMirrorStageRejectsSymlinksBeforeCredentials(t *testing.T) {
	script := mirrorStep(t, "beam-plugin-mirror.XXXXXX")
	const manifest = ".config/omarchy/plugins/eyad.rimokon/manifest.json"
	for _, bad := range []string{"", "LICENSE", "assets/omarchy-panel.png", ".config/omarchy/plugins/eyad.rimokon/unsafe", manifest, "gitlink", "missing manifest", "wrong manifest ID", "malformed manifest", "trailing malformed JSON", "extra JSON document"} {
		t.Run(bad, func(t *testing.T) {
			dir, home := t.TempDir(), t.TempDir()
			tools := packagingTools(t, "bash", "git", "find", "mktemp", "cp", "cat", "jq")
			for _, path := range []string{"LICENSE", "assets/omarchy-panel.png"} {
				ciWorkflowWrite(t, dir, path, "safe fixture\n")
			}
			ciWorkflowWrite(t, dir, manifest, `{"id":"eyad.rimokon"}`)
			ciWorkflowGit(t, home, dir, "init", "-q")
			ciWorkflowGit(t, home, dir, "add", ".")
			ciWorkflowGit(t, home, dir, "commit", "-q", "-m", "fixture")
			switch bad {
			case "":
			case "gitlink":
				ciWorkflowGit(t, home, dir, "update-index", "--add", "--cacheinfo", "160000,0123456789012345678901234567890123456789,.config/omarchy/plugins/eyad.rimokon/submodule")
			case "missing manifest":
				if err := os.Remove(filepath.Join(dir, manifest)); err != nil {
					t.Fatal(err)
				}
			case "wrong manifest ID":
				ciWorkflowWrite(t, dir, manifest, `{"id":"eyad.beam"}`)
			case "malformed manifest":
				ciWorkflowWrite(t, dir, manifest, "{")
			case "trailing malformed JSON":
				ciWorkflowWrite(t, dir, manifest, `{"id":"eyad.rimokon"} {`)
			case "extra JSON document":
				ciWorkflowWrite(t, dir, manifest, `{"id":"eyad.rimokon"} {}`)
			default:
				sentinel := filepath.Join(home, "synthetic-key")
				testFile(t, sentinel, "must never be copied\n", 0600)
				_ = os.Remove(filepath.Join(dir, bad))
				if err := os.Symlink(sentinel, filepath.Join(dir, bad)); err != nil {
					t.Fatal(err)
				}
			}
			output := filepath.Join(home, "outputs")
			testFile(t, output, "", 0600)
			r := runPackaging(t, dir, tools, []string{"RUNNER_TEMP=" + home, "GITHUB_OUTPUT=" + output}, false, "-e", "-c", script)
			got := packagingRead(t, output)
			if bad == "" {
				stage := strings.TrimSpace(strings.TrimPrefix(got, "path="))
				if r.code != 0 || !strings.HasPrefix(got, "path=") || packagingRead(t, filepath.Join(stage, "LICENSE")) != "safe fixture\n" {
					t.Fatalf("safe staging failed: %+v, %q", r, got)
				}
			} else if r.code == 0 || got != "" {
				t.Fatalf("unsafe source accepted: %+v, %q", r, got)
			}
		})
	}
}

func TestPluginMirrorRecheckRejectsMovedOrOldTag(t *testing.T) {
	// The one before the push: the old widget's push has a check like it
	before, _ := beforeAndStep(t, ciWorkflowRead(t, ".github/workflows/plugin-mirror.yml").jobs["mirror"], mirrorPush)
	script := mirrorScript(t, before, "git ls-remote origin")
	const sha = "0123456789012345678901234567890123456789"
	const old = "1234567890123456789012345678901234567890"
	const tag = "refs/tags/v1.2.3"
	const latest = `{"tag_name":"v1.2.3","draft":false}`
	for _, tc := range []struct {
		name, head, refs, release string
		want                      bool
	}{
		{"direct", sha, sha + "\t" + tag + "\n", latest, true},
		{"annotated", sha, old + "\t" + tag + "\n" + sha + "\t" + tag + "^{}\n", latest, true},
		{"wrong checkout", old, sha + "\t" + tag + "\n", latest, false},
		{"moved tag", sha, old + "\t" + tag + "\n", latest, false},
		{"missing tag", sha, "", latest, false},
		{"superseded release", sha, sha + "\t" + tag + "\n", strings.ReplaceAll(latest, "v1.2.3", "v1.2.4"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tools := packagingTools(t, "bash", "awk", "jq")
			shell := "#!" + filepath.Join(tools, "bash") + "\nset -eu\n"
			testFile(t, filepath.Join(tools, "git"), shell+`case "$*" in
  "rev-parse HEAD") printf '%s\n' "$HEAD_FIXTURE" ;;
  "ls-remote origin refs/tags/v1.2.3 refs/tags/v1.2.3^{}") printf '%s' "$REFS_FIXTURE" ;;
  *) exit 99 ;;
esac
`, 0700)
			testFile(t, filepath.Join(tools, "gh"), shell+`[[ "$*" = "api repos/eyadsibai/rimokon/releases/latest" ]]
printf '%s\n' "$RELEASE_FIXTURE"
`, 0700)
			r := runPackaging(t, dir, tools, []string{"HEAD_FIXTURE=" + tc.head, "REFS_FIXTURE=" + tc.refs, "RELEASE_FIXTURE=" + tc.release, "TAG=v1.2.3", "VERIFIED_SHA=" + sha, "GITHUB_REPOSITORY=eyadsibai/rimokon"}, false, "-e", "-c", script)
			if (r.code == 0) != tc.want {
				t.Errorf("recheck acceptance=%v want %v: %+v", r.code == 0, tc.want, r)
			}
		})
	}
}

func TestPluginMirrorsKeepSeparateIdentities(t *testing.T) {
	workflow := remoteSource(t, ".github/workflows/plugin-mirror.yml")
	for _, want := range []string{"RIMOKON_PLUGIN_DEPLOY_KEY", "git@github.com:eyadsibai/omarchy-rimokon-plugin.git", "plugin=.config/omarchy/plugins/eyad.rimokon", "git@github.com:eyadsibai/omarchy-beam-plugin.git", "Stage final legacy plugin", "Push final legacy widget", "steps.verify.outputs.tag == 'v0.13.0'"} {
		if !strings.Contains(workflow, want) {
			t.Errorf("mirror workflow missing %q", want)
		}
	}
	legacy := remoteSource(t, ".github/legacy-plugin/widget.patch")
	for _, want := range []string{"This widget is now Rimokon", "ريموكون", "rimokon --widget-migrate"} {
		if !strings.Contains(legacy, want) {
			t.Errorf("legacy widget notice missing %q", want)
		}
	}
	if strings.Contains(legacy, "manifest.json") {
		t.Fatal("legacy patch must not change its manifest identity")
	}
	readme := remoteSource(t, ".github/legacy-plugin/README.md")
	if !strings.HasPrefix(readme, "# This widget is now Rimokon") || !strings.Contains(readme, "ريموكون") || !strings.Contains(readme, "rimokon --widget-migrate") {
		t.Error("legacy README lacks migration notice")
	}
}

func TestPluginMirrorLegacyStageRejectsSymlinks(t *testing.T) {
	script := mirrorStep(t, "beam-legacy-mirror.XXXXXX")
	// A compact fixture for the pinned archive, independent of checkout depth.
	for _, bad := range []string{"", ".github/legacy-plugin/README.md", "LICENSE", "assets/omarchy-panel.png"} {
		t.Run(bad, func(t *testing.T) {
			dir, scratch := t.TempDir(), t.TempDir()
			tools := packagingTools(t, "bash", "git", "find", "mktemp", "cp", "tar", "jq")
			plugin := ".config/omarchy/plugins/eyad.beam"
			ciWorkflowWrite(t, dir, plugin+"/manifest.json", `{"id":"eyad.beam"}`)
			ciWorkflowWrite(t, dir, plugin+"/Panel.qml", "original\n")
			ciWorkflowGit(t, scratch, dir, "init", "-q")
			ciWorkflowGit(t, scratch, dir, "add", ".")
			ciWorkflowGit(t, scratch, dir, "commit", "-q", "-m", "fixture")
			script := strings.Replace(script, "legacy=274a6148acb23a438e5f3fb7bb74d569dadfdbaa", "legacy=HEAD", 1)
			ciWorkflowWrite(t, dir, ".github/legacy-plugin/widget.patch", "--- a/Panel.qml\n+++ b/Panel.qml\n@@ -1 +1 @@\n-original\n+notice\n")
			ciWorkflowWrite(t, dir, ".github/legacy-plugin/README.md", "legacy notice\n")
			ciWorkflowWrite(t, dir, "LICENSE", "license\n")
			ciWorkflowWrite(t, dir, "assets/omarchy-panel.png", "preview\n")
			if bad != "" {
				sentinel := filepath.Join(scratch, "synthetic-key")
				testFile(t, sentinel, "must never be copied\n", 0600)
				if err := os.Remove(filepath.Join(dir, bad)); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(sentinel, filepath.Join(dir, bad)); err != nil {
					t.Fatal(err)
				}
			}
			output := filepath.Join(scratch, "outputs")
			testFile(t, output, "", 0600)
			r := runPackaging(t, dir, tools, []string{"RUNNER_TEMP=" + scratch, "GITHUB_OUTPUT=" + output}, false, "-e", "-c", script)
			got := packagingRead(t, output)
			if bad == "" {
				stage := strings.TrimSpace(strings.TrimPrefix(got, "path="))
				if r.code != 0 || !strings.HasPrefix(got, "path=") || packagingRead(t, filepath.Join(stage, "Panel.qml")) != "notice\n" {
					t.Fatalf("safe legacy stage failed: %+v, %q", r, got)
				}
			} else if r.code == 0 || got != "" {
				t.Fatalf("unsafe legacy source accepted: %+v, %q", r, got)
			}
		})
	}
}

// The new mirror starts as a separate empty repository. Exercise the exact
// deploy script against a bare local repository, without any real credentials
// or non-file transport, and verify a recovery run does not duplicate a commit.
func TestPluginMirrorBootstrapsEmptyLocalRepository(t *testing.T) {
	script := mirrorStep(t, mirrorPush)
	remote := filepath.Join(t.TempDir(), "mirror.git")
	ciWorkflowGit(t, t.TempDir(), filepath.Dir(remote), "init", "--bare", "-b", "main", remote)
	stage := t.TempDir()
	const manifest = `{"id":"eyad.rimokon"}`
	ciWorkflowWrite(t, stage, "manifest.json", manifest)
	ciWorkflowWrite(t, stage, "README.md", "Rimokon widget\n")
	tools := packagingTools(t, "bash", "git", "mkdir", "chmod", "find", "rm", "cp")
	env := []string{"MIRROR=" + remote, "STAGED=" + stage, "DEPLOY_KEY=synthetic-fixture", "TAG=v0.13.0", "VERIFIED_SHA=0123456789012345678901234567890123456789",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=file"}
	var first string
	for i := range 2 {
		r := runPackaging(t, t.TempDir(), tools, env, false, "-e", "-c", script)
		if r.code != 0 {
			t.Fatalf("deploy %d: %+v", i, r)
		}
		r = runPackaging(t, t.TempDir(), tools, env, false, "-e", "-c", `git --git-dir="$MIRROR" show main:manifest.json; printf '\n'; git --git-dir="$MIRROR" rev-parse main`)
		if r.code != 0 || !strings.HasPrefix(r.out, manifest+"\n") {
			t.Fatalf("wrong mirror identity: %+v", r)
		}
		if i == 0 {
			first = r.out
		} else if r.out != first {
			t.Errorf("recovery changed the published commit: %q, want %q", r.out, first)
		}
	}
}
