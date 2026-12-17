package ci

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const macCommit = "0123456789012345678901234567890123456789"

var macJobs = []string{
	"macos-unit (1/3)", "macos-unit (2/3)", "macos-unit (3/3)",
	"macos-contract-go (1/3)", "macos-contract-go (2/3)", "macos-contract-go (3/3)",
	"macos-app", "homebrew",
}

type fixtureObject map[string]any

func testFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func fixtureRows(t *testing.T, path string, rows []fixtureObject) {
	t.Helper()
	var out strings.Builder
	for _, row := range rows {
		if err := json.NewEncoder(&out).Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	testFile(t, path, out.String(), 0o600)
}

func macRun(id, number int, event, sha string) fixtureObject {
	return fixtureObject{"id": id, "run_number": number, "event": event, "head_sha": sha, "status": "completed"}
}

func macResults(sha, modified, conclusion string) []fixtureObject {
	jobs := []fixtureObject{{"name": "macos", "head_sha": sha, "status": "completed", "conclusion": "success"}}
	for _, name := range macJobs {
		got := "success"
		if name == modified {
			if conclusion == "missing" {
				continue
			}
			got = conclusion
		}
		jobs = append(jobs, fixtureObject{"name": name, "head_sha": sha, "status": "completed", "conclusion": got})
	}
	return jobs
}

func fakeGitHub(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	// API calls return the newline-delimited objects selected by gh api --jq.
	fake := `#!/bin/sh
if [ "$1" = issue ] && [ "$2" = create ]; then
    shift 2
    while [ "$#" -gt 0 ]; do
        if [ "$1" = --body-file ]; then
            cat "$2" >>"$FIXTURE/notices"
            exit
        fi
        shift
    done
fi
if [ "$1" = api ]; then
    for arg; do
        case "$arg" in
            */actions/workflows/ci.yml/runs) cat "$FIXTURE/runs"; exit ;;
            */actions/runs/*/jobs\?*) id=${arg%/jobs\?*}; cat "$FIXTURE/jobs-${id##*/}"; exit ;;
            */issues\?*) [ ! -e "$FIXTURE/notices" ] || cat "$FIXTURE/notices"; exit ;;
        esac
    done
fi
printf 'unexpected gh arguments: %s\n' "$*" >&2
exit 2
`
	testFile(t, filepath.Join(dir, "gh"), fake, 0o755)
	return dir
}

func runMacCheck(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("bash", append([]string{"../../../.github/macos-check.sh"}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FIXTURE="+dir, "GITHUB_REPOSITORY=owner/beam", "GITHUB_SERVER_URL=https://github.com")
	return cmd.CombinedOutput()
}

func TestReleaseMacGate(t *testing.T) {
	for _, tc := range []struct {
		name, sha, event string
		change, result   string
		want             bool
	}{
		{name: "all jobs passed on this commit", sha: macCommit, event: "schedule", want: true},
		{name: "plan skipped macOS", sha: macCommit, event: "push", change: "macos-unit (1/3)", result: "skipped"},
		{name: "jobs passed on another commit", sha: "ffffffffffffffffffffffffffffffffffffffff", event: "schedule"},
		{name: "one shard failed", sha: macCommit, event: "schedule", change: "macos-contract-go (2/3)", result: "failure"},
		{name: "one shard never ran", sha: macCommit, event: "workflow_dispatch", change: "macos-unit (3/3)", result: "missing"},
		{name: "pull request ran on a merge ref", sha: macCommit, event: "pull_request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeGitHub(t)
			fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{macRun(11, 11, tc.event, tc.sha)})
			fixtureRows(t, filepath.Join(dir, "jobs-11"), macResults(tc.sha, tc.change, tc.result))
			out, err := runMacCheck(dir, "require", macCommit)
			if (err == nil) != tc.want {
				t.Fatalf("release accepted = %t, want %t: %v\n%s", err == nil, tc.want, err, out)
			}
			if !tc.want && !strings.Contains(string(out), "No CI run passed all macOS jobs") {
				t.Errorf("release refused for the wrong reason: %s", out)
			}
		})
	}
}

func TestReleaseCannotCombineJobsFromDifferentRuns(t *testing.T) {
	dir := fakeGitHub(t)
	fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{
		macRun(12, 12, "schedule", macCommit), macRun(11, 11, "push", macCommit),
	})
	fixtureRows(t, filepath.Join(dir, "jobs-11"), macResults(macCommit, "macos-app", "missing"))
	fixtureRows(t, filepath.Join(dir, "jobs-12"), macResults(macCommit, "homebrew", "missing"))
	if out, err := runMacCheck(dir, "require", macCommit); err == nil ||
		!strings.Contains(string(out), "No CI run passed all macOS jobs") {
		t.Fatalf("release should require one complete Mac run: %v\n%s", err, out)
	}
}

func TestNightlyMacNoticeOncePerFailure(t *testing.T) {
	dir := fakeGitHub(t)
	runs := []fixtureObject{}
	for id := 1; id <= 5; id++ {
		runs = append(runs, macRun(id, id, "schedule", macCommit))
	}
	fixtureRows(t, filepath.Join(dir, "runs"), runs)
	for _, run := range []struct {
		id, failed string
	}{
		{"1", ""}, {"2", "macos-app"}, {"3", "homebrew"}, {"4", ""}, {"5", "macos-unit (1/3)"},
	} {
		fixtureRows(t, filepath.Join(dir, "jobs-"+run.id), macResults(macCommit, run.failed, "failure"))
	}
	for _, id := range []string{"1", "2", "2", "3", "4", "5"} {
		if out, err := runMacCheck(dir, "notice", id, "main"); err != nil {
			t.Fatalf("nightly %s: %v\n%s", id, err, out)
		}
	}
	notices, err := os.ReadFile(filepath.Join(dir, "notices"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(notices), "<!-- beam-macos-nightly:"); got != 2 ||
		!strings.Contains(string(notices), "<!-- beam-macos-nightly:2 -->") ||
		!strings.Contains(string(notices), "<!-- beam-macos-nightly:5 -->") {
		t.Fatalf("want one notice each for the first and renewed failure, got %q", notices)
	}
}

func TestReleaseChecksMacOSBeforeBuilding(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(workflow)
	check := strings.Index(s, `.github/macos-check.sh require "$(git rev-parse HEAD)"`)
	build := strings.Index(s, "- name: Build Beam.app")
	if check < 0 || build < 0 || check > build {
		t.Fatal("release must check macOS jobs for the checked-out commit before building or publishing")
	}
}

func TestAURInstallsTheMacGateTestDependency(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/aur.yml")
	if err != nil {
		t.Fatal(err)
	}
	// The Arch job runs makepkg --nodeps, so it must supply jq to the Go
	// tests for macos-check.sh even though the package depends on jq.
	for line := range strings.SplitSeq(string(workflow), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "run: pacman -Syu ") && slices.Contains(strings.Fields(line), "jq") {
			return
		}
	}
	t.Fatal("the AUR job must install jq for the macOS gate tests")
}

func TestAURReservesSunshinePorts(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/aur.yml")
	if err != nil {
		t.Fatal(err)
	}
	// This job cannot unshare its network. The screen contracts need the
	// same ephemeral-port reservations as the other Linux CI jobs.
	const setting = "--sysctl net.ipv4.ip_local_reserved_ports=47984,47989,47990,48010"
	if !strings.Contains(string(workflow), setting) {
		t.Fatal("the AUR container must keep Sunshine's ports out of the ephemeral range")
	}
}
