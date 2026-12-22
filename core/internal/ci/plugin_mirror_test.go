package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginMirrorWaitsForRelease(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/plugin-mirror.yml")
	ciWorkflowExcludes(t, "mirror triggers", w.head, "\n  push:")
	ciWorkflowContains(t, "mirror triggers", w.head,
		"\n  workflow_run:\n    workflows: [Release]\n    types: [completed]", "\n  workflow_dispatch:")
	job := w.jobs["mirror"]
	ciWorkflowContains(t, "mirror job", job,
		"github.event.workflow_run.conclusion == 'success'",
		"github.event.workflow_run.event == 'push'",
		"github.event.workflow_run.head_repository.full_name == github.repository",
		"startsWith(github.event.workflow_run.head_branch, 'v')",
		"ref: refs/tags/${{ steps.verify.outputs.tag }}",
		"test \"$(git rev-parse HEAD)\" = \"$VERIFIED_SHA\"")
	gate, deploy := strings.Index(job, "id: verify"), strings.Index(job, "Push the plugin folder")
	if gate < 0 || deploy < gate {
		t.Fatal("published release verification must precede deployment")
	}
}

func TestPluginMirrorRefusesUnpublishedOrUntrustedRelease(t *testing.T) {
	job := ciWorkflowRead(t, ".github/workflows/plugin-mirror.yml").jobs["mirror"]
	_, step, ok := strings.Cut(job, "      - name: Verify the published release\n")
	if !ok {
		t.Fatal("no published release verification")
	}
	step, _, _ = strings.Cut(step, "\n      - ")
	script := ciWorkflowScript(t, step)
	const sha = "0123456789012345678901234567890123456789"
	const repo = "eyadsibai/beam-tv"
	const release = `{"tagName":"v1.2.3","isDraft":false,"assets":[{"name":"beam-linux-amd64"},{"name":"beam-linux-arm64"},{"name":"SHA256SUMS"}]}`
	const run = `{"workflow_run":{"conclusion":"success","event":"push","head_repository":{"full_name":"eyadsibai/beam-tv"},"head_branch":"v1.2.3","head_sha":"` + sha + `"}}`
	for _, tc := range []struct {
		name, event, payload, published, resolved string
		want                                      bool
	}{
		{"successful tag", "workflow_run", run, release, sha, true},
		{"manual tag", "workflow_dispatch", `{"inputs":{"tag":"v1.2.3"}}`, release, sha, true},
		{"fork", "workflow_run", strings.ReplaceAll(run, repo, "other/beam-tv"), release, sha, false},
		{"failed release", "workflow_run", strings.ReplaceAll(run, "success", "failure"), release, sha, false},
		{"non-push", "workflow_run", strings.ReplaceAll(run, "push", "workflow_dispatch"), release, sha, false},
		{"branch", "workflow_run", strings.ReplaceAll(run, "v1.2.3", "main"), release, sha, false},
		{"moved tag", "workflow_run", run, release, strings.Repeat("1", 40), false},
		{"draft", "workflow_run", run, strings.ReplaceAll(release, "false", "true"), sha, false},
		{"missing asset", "workflow_run", run, strings.ReplaceAll(release, "SHA256SUMS", "other"), sha, false},
		{"missing release", "workflow_run", run, "", sha, false},
		{"bad manual input", "workflow_dispatch", `{"inputs":{"tag":"main"}}`, release, sha, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tools := packagingTools(t, "bash", "jq")
			testFile(t, filepath.Join(dir, "event"), tc.payload, 0600)
			testFile(t, filepath.Join(dir, "outputs"), "", 0600)
			testFile(t, filepath.Join(tools, "gh"), "#!"+filepath.Join(tools, "bash")+"\n"+`set -eu
case "$1" in
  release) test -n "$PUBLISHED"; printf '%s\n' "$PUBLISHED" ;;
  api) printf '%s\n' "$RESOLVED" ;;
  *) exit 99 ;;
esac
`, 0700)
			env := []string{"GITHUB_EVENT_NAME=" + tc.event, "GITHUB_EVENT_PATH=" + filepath.Join(dir, "event"), "GITHUB_REPOSITORY=" + repo,
				"GITHUB_OUTPUT=" + filepath.Join(dir, "outputs"), "PUBLISHED=" + tc.published, "RESOLVED=" + tc.resolved}
			r := runPackaging(t, dir, tools, env, false, "-e", "-c", script)
			got, err := os.ReadFile(filepath.Join(dir, "outputs"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.want {
				if r.code != 0 || string(got) != "tag=v1.2.3\nsha="+sha+"\n" {
					t.Errorf("verified release was rejected: %+v, %q", r, got)
				}
			} else if r.code == 0 || len(got) != 0 {
				t.Errorf("untrusted release was accepted: %+v, %q", r, got)
			}
		})
	}
}
