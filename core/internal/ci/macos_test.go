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
	return fixtureObject{"id": id, "run_number": number, "event": event, "head_sha": sha, "status": "completed", "run_attempt": 1}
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
            if [ -e "$FIXTURE/fail-create" ]; then
                echo 'issue creation failed' >&2
                exit 1
            fi
            cat "$2" >>"$FIXTURE/notices"
            if [ -e "$FIXTURE/lost-create-response" ]; then
                echo 'issue response interrupted' >&2
                exit 1
            fi
            exit 0
        fi
        shift
    done
fi
if [ "$1" = api ]; then
    for arg; do
        case "$arg" in
            */actions/workflows/ci.yml/runs)
                for filter; do
                    if [ "$filter" = status=completed ]; then
                        jq -c 'select(.status == "completed")' "$FIXTURE/runs"
                        exit
                    fi
                done
                cat "$FIXTURE/runs"
                exit ;;
            */actions/runs/*/jobs\?*)
                id=${arg%/jobs\?*}; id=${id##*/}
                cat "$FIXTURE/jobs-$id" || exit
                if [ -e "$FIXTURE/live-after-jobs-$id" ]; then
                    cp "$FIXTURE/live-after-jobs-$id" "$FIXTURE/live-$id"
                fi
                exit ;;
            */actions/runs/*)
                id=${arg##*/}
                if [ -e "$FIXTURE/fail-live-$id" ]; then exit 1; fi
                if [ -e "$FIXTURE/live-$id" ]; then source="$FIXTURE/live-$id"; else source="$FIXTURE/runs"; fi
                jq -r --arg id "$id" 'select((.id | tostring) == $id) | [.head_sha, .status, .run_attempt] | @tsv' "$source"
                exit ;;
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
	// releaseGateScript also checks that the gate precedes the app build.
	s := releaseGateScript(t)
	for _, want := range []string{`target=$(git rev-parse HEAD)`, `git show "$GITHUB_WORKFLOW_SHA:.github/macos-check.sh"`, `bash "$checker" require "$target"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("release gate must use the trusted verifier on the checked-out commit: missing %q", want)
		}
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
	// Neither the PR check nor the release packaging can unshare its network.
	// The screen contracts need the same reservations as the other Linux CI jobs.
	const setting = "net.ipv4.ip_local_reserved_ports=36866,47984,47989,47990,48010"
	for _, workflow := range []string{"aur.yml", "release.yml"} {
		t.Run(workflow, func(t *testing.T) {
			options := aurContainerOptions(t, workflow)
			index := slices.Index(options, setting)
			if index <= 0 || options[index-1] != "--sysctl" {
				t.Fatal("the AUR container must keep Sunshine's ports out of the ephemeral range")
			}
		})
	}
}

// The release packaging runs the same process-lifecycle tests as the AUR PR
// job. Both need an init to reap an orphaned command after it has stopped.
func TestAURReleaseUsesAnInit(t *testing.T) {
	if !slices.Contains(aurContainerOptions(t, "release.yml"), "--init") {
		t.Fatal("the release AUR container must use --init to reap stopped command descendants")
	}
}

func aurContainerOptions(t *testing.T, filename string) []string {
	t.Helper()
	workflow, err := os.ReadFile("../../../.github/workflows/" + filename)
	if err != nil {
		t.Fatal(err)
	}
	_, job, found := strings.Cut(string(workflow), "\n  aur:\n")
	if !found {
		t.Fatalf("%s has no AUR job", filename)
	}
	inContainer := false
	for line := range strings.SplitSeq(job, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, "    ") {
			break // next job
		}
		if line == "    container:" {
			inContainer = true
			continue
		}
		if !inContainer {
			continue
		}
		if !strings.HasPrefix(line, "      ") {
			break // the container's mapping ended
		}
		if options, ok := strings.CutPrefix(line, "      options:"); ok {
			options, _, _ = strings.Cut(options, "#")
			return strings.Fields(strings.Trim(strings.TrimSpace(options), `"'`))
		}
	}
	return nil
}

// A completed failing night may never have delivered its issue. A later failure
// in the same streak must try again, and a late event for an earlier run must
// not duplicate the delivered notice.
func TestNightlyMacNoticeRetriesUndeliveredStreak(t *testing.T) {
	dir := fakeGitHub(t)
	var runs []fixtureObject
	for n := 1; n <= 6; n++ {
		runs = append(runs, macRun(n, n, "schedule", macCommit))
	}
	fixtureRows(t, filepath.Join(dir, "runs"), runs)
	for _, run := range []struct{ id, failed string }{
		{"1", ""}, {"2", "macos-app"}, {"3", "homebrew"},
		{"4", "macos-unit (2/3)"}, {"5", ""}, {"6", "macos-app"},
	} {
		fixtureRows(t, filepath.Join(dir, "jobs-"+run.id), macResults(macCommit, run.failed, "failure"))
	}
	unavailable := filepath.Join(dir, "fail-create")
	testFile(t, unavailable, "", 0o600)
	if out, err := runMacCheck(dir, "notice", "2", "main"); err == nil || !strings.Contains(string(out), "issue creation failed") {
		t.Fatalf("expected issue delivery failure: %v\n%s", err, out)
	}
	if err := os.Remove(unavailable); err != nil {
		t.Fatal(err)
	}
	if out, err := runMacCheck(dir, "notice", "3", "main"); err != nil {
		t.Fatalf("retry notice: %v\n%s", err, out)
	}
	notices, err := os.ReadFile(filepath.Join(dir, "notices"))
	if err != nil || !strings.Contains(string(notices), "/actions/runs/3)") {
		t.Fatalf("the next failed night never delivered a notice: %v\n%s", err, notices)
	}
	for _, id := range []string{"2", "4", "3", "5", "6", "6"} {
		if out, err := runMacCheck(dir, "notice", id, "main"); err != nil {
			t.Fatalf("nightly %s: %v\n%s", id, err, out)
		}
	}
	notices, err = os.ReadFile(filepath.Join(dir, "notices"))
	if err != nil || strings.Count(string(notices), "<!-- beam-macos-nightly:") != 2 ||
		!strings.Contains(string(notices), "<!-- beam-macos-nightly:2 -->") ||
		!strings.Contains(string(notices), "<!-- beam-macos-nightly:6 -->") {
		t.Fatalf("want only the two failure streak notices: %v\n%s", err, notices)
	}
}

func TestNightlyMacNoticeLostCreateResponse(t *testing.T) {
	dir := fakeGitHub(t)
	fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{
		macRun(30, 30, "schedule", macCommit), macRun(31, 31, "schedule", macCommit),
	})
	for _, id := range []string{"30", "31"} {
		fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
	}
	interrupted := filepath.Join(dir, "lost-create-response")
	testFile(t, interrupted, "", 0o600)
	if out, err := runMacCheck(dir, "notice", "30", "main"); err == nil || !strings.Contains(string(out), "issue response interrupted") {
		t.Fatalf("expected lost response after creation: %v\n%s", err, out)
	}
	if err := os.Remove(interrupted); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"31", "30"} {
		if out, err := runMacCheck(dir, "notice", id, "main"); err != nil {
			t.Fatalf("nightly %s: %v\n%s", id, err, out)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "notices"))
	if err != nil || strings.Count(string(data), "<!-- beam-macos-nightly:30 -->") != 1 ||
		strings.Count(string(data), "<!-- beam-macos-nightly:") != 1 {
		t.Fatalf("delivery succeeded once even though the response was lost: %v\n%s", err, data)
	}
}

// The release gate executes against the tag's tree, which need not contain the
// verifier shipped with the workflow that is replaying it.
func releaseGateScript(t *testing.T) string {
	t.Helper()
	workflow, err := os.ReadFile("../../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, step, found := strings.Cut(string(workflow), "      - name: Require successful macOS CI on this commit\n")
	gate, _, beforeBuild := strings.Cut(step, "      - name: Build Beam.app\n")
	if !found || !beforeBuild || strings.Contains(gate, "      - name:") {
		t.Fatal("expected the release gate immediately before the app build")
	}
	_, run, found := strings.Cut(gate, "        run: ")
	if !found {
		t.Fatal("release gate has no script")
	}
	if !strings.HasPrefix(run, "|\n") {
		return strings.TrimSpace(run)
	}
	var lines []string
	for line := range strings.SplitSeq(strings.TrimPrefix(run, "|\n"), "\n") {
		if line != "" && !strings.HasPrefix(line, "          ") {
			t.Fatalf("unexpected release gate indentation: %q", line)
		}
		lines = append(lines, strings.TrimPrefix(line, "          "))
	}
	return strings.Join(lines, "\n")
}

func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestReleaseMacGateReplaysHistoricalTag(t *testing.T) {
	// Local git history only. The tagged revision predates macos-check.sh.
	source := t.TempDir()
	fixtureGit(t, source, "init", "--quiet")
	testFile(t, filepath.Join(source, "README"), "historical version\n", 0o600)
	fixtureGit(t, source, "add", "README")
	fixtureGit(t, source, "commit", "--quiet", "-m", "old release")
	target := fixtureGit(t, source, "rev-parse", "HEAD")
	fixtureGit(t, source, "tag", "v1.0.0")
	if err := os.Mkdir(filepath.Join(source, ".github"), 0o700); err != nil {
		t.Fatal(err)
	}
	checker, err := os.ReadFile("../../../.github/macos-check.sh")
	if err != nil {
		t.Fatal(err)
	}
	testFile(t, filepath.Join(source, ".github", "macos-check.sh"), string(checker), 0o755)
	fixtureGit(t, source, "add", ".github/macos-check.sh")
	fixtureGit(t, source, "commit", "--quiet", "-m", "workflow verifier")
	workflowSHA := fixtureGit(t, source, "rev-parse", "HEAD")
	checkout := t.TempDir()
	fixtureGit(t, checkout, "clone", "--quiet", "--depth=1", "--branch", "v1.0.0", "file://"+source, ".")
	if _, err := os.Stat(filepath.Join(checkout, ".github", "macos-check.sh")); !os.IsNotExist(err) {
		t.Fatalf("expected historical tag without verifier: %v", err)
	}
	dir := fakeGitHub(t)
	script := releaseGateScript(t)
	for _, tc := range []struct {
		name, testedSHA string
		pass            bool
	}{
		{"exact target passed", target, true},
		{"only workflow revision passed", workflowSHA, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{macRun(11, 11, "schedule", tc.testedSHA)})
			fixtureRows(t, filepath.Join(dir, "jobs-11"), macResults(tc.testedSHA, "", ""))
			cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", script)
			cmd.Dir = checkout
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
				"FIXTURE="+dir, "GITHUB_REPOSITORY=owner/beam", "GITHUB_SERVER_URL=https://github.com",
				"GITHUB_WORKFLOW_SHA="+workflowSHA, "GITHUB_WORKSPACE="+checkout, "RUNNER_TEMP="+t.TempDir())
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.pass {
				t.Fatalf("historical release accepted = %t, want %t: %v\n%s", err == nil, tc.pass, err, out)
			}
			if !tc.pass && !strings.Contains(string(out), "No CI run passed all macOS jobs on "+target) {
				t.Errorf("gate refused for the wrong reason: %s", out)
			}
			if got := fixtureGit(t, checkout, "rev-parse", "HEAD"); got != target {
				t.Errorf("gate changed target checkout to %s", got)
			}
		})
	}
}

func TestNightlyMacNoticeRecognizesLegacyMarkerLaterInStreak(t *testing.T) {
	dir := fakeGitHub(t)
	fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{
		macRun(40, 40, "schedule", macCommit), macRun(41, 41, "schedule", macCommit),
		macRun(42, 42, "schedule", macCommit), macRun(43, 43, "schedule", macCommit),
	})
	for _, id := range []string{"40", "41", "43"} {
		fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
	}
	fixtureRows(t, filepath.Join(dir, "jobs-42"), macResults(macCommit, "", ""))
	// An older notifier recorded a marker for a later completed run. Replaying
	// the earlier event must recognize the notice in that same failure streak.
	const legacy = "<!-- beam-macos-nightly:41 -->\n"
	testFile(t, filepath.Join(dir, "notices"), legacy, 0o600)
	if out, err := runMacCheck(dir, "notice", "40", "main"); err != nil {
		t.Fatalf("replayed earlier event: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "notices")); err != nil || string(got) != legacy {
		t.Fatalf("replay duplicated a legacy notice: %v\n%s", err, got)
	}
	if out, err := runMacCheck(dir, "notice", "43", "main"); err != nil {
		t.Fatalf("new streak: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "notices")); err != nil ||
		strings.Count(string(got), "<!-- beam-macos-nightly:") != 2 ||
		!strings.Contains(string(got), "<!-- beam-macos-nightly:43 -->") {
		t.Fatalf("recovery must start a new streak: %v\n%s", err, got)
	}
}

func TestNightlyMacNoticeUnknownHistoryFails(t *testing.T) {
	dir := fakeGitHub(t)
	fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{
		macRun(50, 50, "schedule", macCommit), macRun(51, 51, "schedule", macCommit),
	})
	fixtureRows(t, filepath.Join(dir, "jobs-51"), macResults(macCommit, "macos-app", "failure"))
	// The previous run's jobs API fails. The notifier must not report success
	// or create an issue based on an unknown history state.
	out, err := runMacCheck(dir, "notice", "51", "main")
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 2 {
		t.Fatalf("want an API-check failure, got %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "notices")); !os.IsNotExist(err) {
		t.Fatalf("unknown history recorded an issue: %v", err)
	}
}

func TestNightlyMacNoticeWaitsForPendingSeparator(t *testing.T) {
	for _, passes := range []bool{true, false} {
		name := "pending night fails"
		if passes {
			name = "pending night passes"
		}
		t.Run(name, func(t *testing.T) {
			dir := fakeGitHub(t)
			runs := []fixtureObject{
				macRun(60, 60, "schedule", macCommit), macRun(61, 61, "schedule", macCommit),
				macRun(62, 62, "schedule", macCommit),
			}
			runs[1]["status"] = "in_progress"
			fixtureRows(t, filepath.Join(dir, "runs"), runs)
			for _, id := range []string{"60", "62"} {
				fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
			}
			const first = "<!-- beam-macos-nightly:60 -->\n"
			notes := filepath.Join(dir, "notices")
			testFile(t, notes, first, 0o600)
			// Run 62 finished before 61. Its streak is uncertain until 61
			// completes, so it must neither post a duplicate nor report success.
			out, err := runMacCheck(dir, "notice", "62", "main")
			if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 2 || !strings.Contains(string(out), "61") {
				t.Fatalf("pending boundary must defer delivery: %v\n%s", err, out)
			}
			if got, err := os.ReadFile(notes); err != nil || string(got) != first {
				t.Fatalf("pending boundary created a premature notice: %v\n%s", err, got)
			}
			runs[1]["status"] = "completed"
			fixtureRows(t, filepath.Join(dir, "runs"), runs)
			failed := "macos-app"
			if passes {
				failed = ""
			}
			fixtureRows(t, filepath.Join(dir, "jobs-61"), macResults(macCommit, failed, "failure"))
			if out, err := runMacCheck(dir, "notice", "61", "main"); err != nil {
				t.Fatalf("resolving notice event: %v\n%s", err, out)
			}
			want := 1
			if passes {
				want = 2
			}
			got, err := os.ReadFile(notes)
			if err != nil || strings.Count(string(got), "<!-- beam-macos-nightly:") != want ||
				passes != strings.Contains(string(got), "<!-- beam-macos-nightly:62 -->") {
				t.Fatalf("resolved streaks: want %d notices: %v\n%s", want, err, got)
			}
			if out, err := runMacCheck(dir, "notice", "62", "main"); err != nil {
				t.Fatalf("replayed deferred event: %v\n%s", err, out)
			}
			if after, err := os.ReadFile(notes); err != nil || string(after) != string(got) {
				t.Fatalf("replayed event duplicated its issue: %v\n%s", err, after)
			}
		})
	}
}

func TestNightlyMacNoticeCanDeliverBeforeLaterPendingNight(t *testing.T) {
	dir := fakeGitHub(t)
	pending := macRun(71, 71, "schedule", macCommit)
	pending["status"] = "queued"
	fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{macRun(70, 70, "schedule", macCommit), pending})
	fixtureRows(t, filepath.Join(dir, "jobs-70"), macResults(macCommit, "macos-app", "failure"))
	if out, err := runMacCheck(dir, "notice", "70", "main"); err != nil {
		t.Fatalf("later pending night must not delay this failure: %v\n%s", err, out)
	}
	notes, err := os.ReadFile(filepath.Join(dir, "notices"))
	if err != nil || !strings.Contains(string(notes), "<!-- beam-macos-nightly:70 -->") {
		t.Fatalf("missing notice before a later pending night: %v\n%s", err, notes)
	}
}

func TestNightlyMacNoticeReconcilesDroppedResolution(t *testing.T) {
	for _, passes := range []bool{true, false} {
		name := "separator fails"
		if passes {
			name = "separator passes"
		}
		t.Run(name, func(t *testing.T) {
			dir := fakeGitHub(t)
			runs := []fixtureObject{
				macRun(80, 80, "schedule", macCommit), macRun(81, 81, "schedule", macCommit),
				macRun(82, 82, "schedule", macCommit),
			}
			runs[1]["status"] = "in_progress"
			fixtureRows(t, filepath.Join(dir, "runs"), runs)
			for _, id := range []string{"80", "82"} {
				fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
			}
			const first = "<!-- beam-macos-nightly:80 -->\n"
			notes := filepath.Join(dir, "notices")
			testFile(t, notes, first, 0o600)
			if out, err := runMacCheck(dir, "notice", "82", "main"); err == nil {
				t.Fatalf("expected unresolved separator to defer: %s", out)
			}
			if got, err := os.ReadFile(notes); err != nil || string(got) != first {
				t.Fatalf("deferred run recorded a notice: %v\n%s", err, got)
			}
			// 81 completes, but its notification workflow is replaced before
			// it runs. The next recovery must reconcile the failed run 82.
			runs[1]["status"] = "completed"
			runs = append(runs, macRun(83, 83, "schedule", macCommit))
			fixtureRows(t, filepath.Join(dir, "runs"), runs)
			failed := "macos-app"
			if passes {
				failed = ""
			}
			fixtureRows(t, filepath.Join(dir, "jobs-81"), macResults(macCommit, failed, "failure"))
			fixtureRows(t, filepath.Join(dir, "jobs-83"), macResults(macCommit, "", ""))
			if out, err := runMacCheck(dir, "notice", "83", "main"); err != nil {
				t.Fatalf("recovery event: %v\n%s", err, out)
			}
			want := 1
			if passes {
				want = 2
			}
			got, err := os.ReadFile(notes)
			if err != nil || strings.Count(string(got), "<!-- beam-macos-nightly:") != want ||
				passes != strings.Contains(string(got), "<!-- beam-macos-nightly:82 -->") {
				t.Fatalf("recovery must reconcile the failed neighboring streak: want %d notices: %v\n%s", want, err, got)
			}
			for _, id := range []string{"83", "82", "81"} {
				if out, err := runMacCheck(dir, "notice", id, "main"); err != nil {
					t.Fatalf("replayed event %s: %v\n%s", id, err, out)
				}
			}
			if after, err := os.ReadFile(notes); err != nil || string(after) != string(got) {
				t.Fatalf("replayed event duplicated its issue: %v\n%s", err, after)
			}
		})
	}
}

func TestNightlyMacNoticeReconcilesBothAdjacentStreaks(t *testing.T) {
	for _, tc := range []struct{ name, recorded string }{
		{"neither recorded", ""}, {"preceding recorded", "90"}, {"following recorded", "92"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeGitHub(t)
			fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{
				macRun(90, 90, "schedule", macCommit), macRun(91, 91, "schedule", macCommit),
				macRun(92, 92, "schedule", macCommit),
			})
			for _, id := range []string{"90", "92"} {
				fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
			}
			fixtureRows(t, filepath.Join(dir, "jobs-91"), macResults(macCommit, "", ""))
			notes := filepath.Join(dir, "notices")
			if tc.recorded != "" {
				testFile(t, notes, "<!-- beam-macos-nightly:"+tc.recorded+" -->\n", 0o600)
			}
			for range 2 {
				if out, err := runMacCheck(dir, "notice", "91", "main"); err != nil {
					t.Fatalf("recovery between two streaks: %v\n%s", err, out)
				}
			}
			got, err := os.ReadFile(notes)
			if err != nil || strings.Count(string(got), "<!-- beam-macos-nightly:") != 2 ||
				strings.Count(string(got), "<!-- beam-macos-nightly:90 -->") != 1 ||
				strings.Count(string(got), "<!-- beam-macos-nightly:92 -->") != 1 {
				t.Fatalf("want one notice each side of successful night: %v\n%s", err, got)
			}
		})
	}
}

func TestNightlyMacNoticeDeferredStreakDoesNotBlockOtherSide(t *testing.T) {
	dir := fakeGitHub(t)
	pending := macRun(100, 100, "schedule", macCommit)
	pending["status"] = "in_progress"
	fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{
		pending, macRun(101, 101, "schedule", macCommit), macRun(102, 102, "schedule", macCommit),
		macRun(103, 103, "schedule", macCommit),
	})
	for _, id := range []string{"101", "103"} {
		fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
	}
	fixtureRows(t, filepath.Join(dir, "jobs-102"), macResults(macCommit, "", ""))
	out, err := runMacCheck(dir, "notice", "102", "main")
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 2 || !strings.Contains(string(out), "100") {
		t.Fatalf("uncertain preceding streak must remain deferred: %v\n%s", err, out)
	}
	notes, err := os.ReadFile(filepath.Join(dir, "notices"))
	if err != nil || strings.Count(string(notes), "<!-- beam-macos-nightly:") != 1 ||
		!strings.Contains(string(notes), "<!-- beam-macos-nightly:103 -->") {
		t.Fatalf("known following streak must still be noticed independently: %v\n%s", err, notes)
	}
}

func TestNightlyMacNoticeWithoutNewerMarkerDoesNotReadFutureJobs(t *testing.T) {
	dir := fakeGitHub(t)
	fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{macRun(110, 110, "schedule", macCommit), macRun(111, 111, "schedule", macCommit), macRun(112, 112, "schedule", macCommit)})
	fixtureRows(t, filepath.Join(dir, "jobs-110"), macResults(macCommit, "", ""))
	fixtureRows(t, filepath.Join(dir, "jobs-111"), macResults(macCommit, "macos-app", "failure"))
	// The later completed run's jobs endpoint is unavailable. With no later
	// marker it has no bearing on whether the confirmed failure was delivered.
	if out, err := runMacCheck(dir, "notice", "111", "main"); err != nil {
		t.Fatalf("known failure must deliver without looking up unmarked future jobs: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "notices")); err != nil || !strings.Contains(string(got), "<!-- beam-macos-nightly:111 -->") {
		t.Fatalf("missing notice: %v\n%s", err, got)
	}
}

func TestNightlyMacNoticeNewerMarkerMustBeInSameStreak(t *testing.T) {
	for _, tc := range []struct {
		boundary    string
		code, count int
	}{
		{"failed", 0, 1}, {"passed", 0, 2}, {"unknown", 2, 1}, {"pending", 2, 1},
	} {
		t.Run(tc.boundary, func(t *testing.T) {
			dir := fakeGitHub(t)
			runs := []fixtureObject{macRun(120, 120, "schedule", macCommit), macRun(121, 121, "schedule", macCommit), macRun(122, 122, "schedule", macCommit), macRun(123, 123, "schedule", macCommit)}
			if tc.boundary == "pending" {
				runs[1]["status"] = "queued"
			}
			fixtureRows(t, filepath.Join(dir, "runs"), runs)
			for _, id := range []string{"120", "122"} {
				fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
			}
			if tc.boundary == "failed" {
				fixtureRows(t, filepath.Join(dir, "jobs-121"), macResults(macCommit, "macos-app", "failure"))
			}
			if tc.boundary == "passed" {
				fixtureRows(t, filepath.Join(dir, "jobs-121"), macResults(macCommit, "", ""))
			}
			// 123 has no jobs response and no marker. No scan should need it.
			notes := filepath.Join(dir, "notices")
			testFile(t, notes, "<!-- beam-macos-nightly:122 -->\n", 0o600)
			assertNoticeExit(t, dir, "120", tc.code)
			got, err := os.ReadFile(notes)
			if err != nil || strings.Count(string(got), "<!-- beam-macos-nightly:") != tc.count || (tc.count == 2) != strings.Contains(string(got), "<!-- beam-macos-nightly:120 -->") {
				t.Fatalf("wrong streak for %s: %v\n%s", tc.boundary, err, got)
			}
		})
	}
}

func assertNoticeExit(t *testing.T, dir, id string, want int) {
	t.Helper()
	out, err := runMacCheck(dir, "notice", id, "main")
	code := 0
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			code = e.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	if code != want {
		t.Fatalf("notice %s exit %d, want %d\n%s", id, code, want, out)
	}
}

func TestNightlyMacNoticeStaleNeighborAttemptDefers(t *testing.T) {
	for _, direction := range []string{"older", "newer"} {
		for _, passes := range []bool{false, true} {
			resolution := "fails"
			if passes {
				resolution = "passes"
			}
			t.Run(direction+" "+resolution, func(t *testing.T) {
				dir := fakeGitHub(t)
				runs := []fixtureObject{macRun(130, 130, "schedule", macCommit), macRun(131, 131, "schedule", macCommit), macRun(132, 132, "schedule", macCommit)}
				fixtureRows(t, filepath.Join(dir, "runs"), runs)
				current, marked := "132", "130"
				if direction == "newer" {
					current, marked = "130", "132"
				}
				for _, id := range []string{"130", "132"} {
					fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
				}
				// The snapshot says completed. GitHub starts a second attempt,
				// so its latest jobs are pending instead of a failed night.
				live := macRun(131, 131, "schedule", macCommit)
				live["status"] = "in_progress"
				live["run_attempt"] = 2
				fixtureRows(t, filepath.Join(dir, "live-131"), []fixtureObject{live})
				jobs := macResults(macCommit, "", "")
				for _, job := range jobs {
					job["status"] = "queued"
					job["conclusion"] = nil
				}
				fixtureRows(t, filepath.Join(dir, "jobs-131"), jobs)
				notes := filepath.Join(dir, "notices")
				first := "<!-- beam-macos-nightly:" + marked + " -->\n"
				testFile(t, notes, first, 0o600)
				assertNoticeExit(t, dir, current, 2)
				if got, err := os.ReadFile(notes); err != nil || string(got) != first {
					t.Fatalf("pending attempt counted as failed: %v\n%s", err, got)
				}
				// The list can still report attempt 1; the stable completed live
				// attempt 2 is the real outcome to reconcile.
				live["status"] = "completed"
				fixtureRows(t, filepath.Join(dir, "live-131"), []fixtureObject{live})
				failed := "macos-app"
				if passes {
					failed = ""
				}
				fixtureRows(t, filepath.Join(dir, "jobs-131"), macResults(macCommit, failed, "failure"))
				assertNoticeExit(t, dir, "131", 0)
				got, err := os.ReadFile(notes)
				wantCount := 1
				if passes {
					wantCount = 2
				}
				if err != nil || strings.Count(string(got), "<!-- beam-macos-nightly:") != wantCount || passes != strings.Contains(string(got), "<!-- beam-macos-nightly:"+current+" -->") {
					t.Fatalf("resolved attempts want %d notices: %v\n%s", wantCount, err, got)
				}
			})
		}
	}
}

func TestNightlyMacNoticeRejectsChangedCurrentAttempt(t *testing.T) {
	for _, mode := range []string{"pending before jobs", "changed after jobs", "live API unavailable"} {
		t.Run(mode, func(t *testing.T) {
			dir := fakeGitHub(t)
			run := macRun(140, 140, "schedule", macCommit)
			fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{run})
			fixtureRows(t, filepath.Join(dir, "jobs-140"), macResults(macCommit, "macos-app", "failure"))
			switch mode {
			case "pending before jobs":
				run["status"] = "queued"
				run["run_attempt"] = 2
				fixtureRows(t, filepath.Join(dir, "live-140"), []fixtureObject{run})
			case "changed after jobs":
				run["run_attempt"] = 2
				fixtureRows(t, filepath.Join(dir, "live-after-jobs-140"), []fixtureObject{run})
			case "live API unavailable":
				testFile(t, filepath.Join(dir, "fail-live-140"), "", 0o600)
			}
			assertNoticeExit(t, dir, "140", 2)
			if _, err := os.Stat(filepath.Join(dir, "notices")); !os.IsNotExist(err) {
				t.Fatalf("unverified current attempt posted a notice: %v", err)
			}
		})
	}
}

func TestNightlyMacNoticeRecoveryIgnoresNeighborRerun(t *testing.T) {
	for _, direction := range []string{"older", "newer"} {
		t.Run(direction, func(t *testing.T) {
			dir := fakeGitHub(t)
			runs := []fixtureObject{macRun(150, 150, "schedule", macCommit), macRun(151, 151, "schedule", macCommit), macRun(152, 152, "schedule", macCommit)}
			fixtureRows(t, filepath.Join(dir, "runs"), runs)
			for _, id := range []string{"150", "152"} {
				fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
			}
			fixtureRows(t, filepath.Join(dir, "jobs-151"), macResults(macCommit, "", ""))
			pending, known := "150", "152"
			n := 0
			if direction == "newer" {
				pending, known = "152", "150"
				n = 2
			}
			runs[n]["status"] = "queued"
			runs[n]["run_attempt"] = 2
			fixtureRows(t, filepath.Join(dir, "live-"+pending), []fixtureObject{runs[n]})
			assertNoticeExit(t, dir, "151", 0)
			got, err := os.ReadFile(filepath.Join(dir, "notices"))
			if err != nil || strings.Count(string(got), "<!-- beam-macos-nightly:") != 1 || !strings.Contains(string(got), "<!-- beam-macos-nightly:"+known+" -->") {
				t.Fatalf("recovery counted pending neighbor: %v\n%s", err, got)
			}
		})
	}
}

func TestNightlyMacNoticeInvalidLiveNeighborFailsClosed(t *testing.T) {
	for _, direction := range []string{"older", "newer"} {
		for _, mode := range []string{"API unavailable", "invalid attempt", "wrong SHA", "invalid status", "changed after jobs"} {
			t.Run(direction+" "+mode, func(t *testing.T) {
				dir := fakeGitHub(t)
				fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{macRun(160, 160, "schedule", macCommit), macRun(161, 161, "schedule", macCommit)})
				current, neighbor, neighborNumber := "161", "160", 160
				if direction == "newer" {
					current, neighbor, neighborNumber = "160", "161", 161
				}
				for _, id := range []string{"160", "161"} {
					fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
				}
				notes := filepath.Join(dir, "notices")
				first := "<!-- beam-macos-nightly:" + neighbor + " -->\n"
				testFile(t, notes, first, 0o600)
				live := macRun(neighborNumber, neighborNumber, "schedule", macCommit)
				switch mode {
				case "API unavailable":
					testFile(t, filepath.Join(dir, "fail-live-"+neighbor), "", 0o600)
				case "invalid attempt":
					live["run_attempt"] = ""
				case "wrong SHA":
					live["head_sha"] = strings.Repeat("a", 40)
				case "invalid status":
					live["status"] = "not-a-status"
				case "changed after jobs":
					live["run_attempt"] = 2
				}
				if mode == "changed after jobs" {
					fixtureRows(t, filepath.Join(dir, "live-after-jobs-"+neighbor), []fixtureObject{live})
				} else if mode != "API unavailable" {
					fixtureRows(t, filepath.Join(dir, "live-"+neighbor), []fixtureObject{live})
				}
				assertNoticeExit(t, dir, current, 2)
				if got, err := os.ReadFile(notes); err != nil || string(got) != first {
					t.Fatalf("unverified neighbor suppressed or duplicated delivery: %v\n%s", err, got)
				}
			})
		}
	}
}

func TestNightlyMacNoticeRecoveryLiveAPIFailureDoesNotBlockOtherSide(t *testing.T) {
	dir := fakeGitHub(t)
	fixtureRows(t, filepath.Join(dir, "runs"), []fixtureObject{macRun(170, 170, "schedule", macCommit), macRun(171, 171, "schedule", macCommit), macRun(172, 172, "schedule", macCommit)})
	for _, id := range []string{"170", "172"} {
		fixtureRows(t, filepath.Join(dir, "jobs-"+id), macResults(macCommit, "macos-app", "failure"))
	}
	fixtureRows(t, filepath.Join(dir, "jobs-171"), macResults(macCommit, "", ""))
	testFile(t, filepath.Join(dir, "fail-live-170"), "", 0o600)
	assertNoticeExit(t, dir, "171", 2)
	got, err := os.ReadFile(filepath.Join(dir, "notices"))
	if err != nil || strings.Count(string(got), "<!-- beam-macos-nightly:") != 1 || !strings.Contains(string(got), "<!-- beam-macos-nightly:172 -->") {
		t.Fatalf("unknown preceding streak must not block known following streak: %v\n%s", err, got)
	}
}
