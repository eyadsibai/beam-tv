package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestHostedScheduleWorkflow(t *testing.T) {
	root := packagingRoot(t)
	if _, err := os.Stat(filepath.Join(root, ".github/workflows")); os.IsNotExist(err) {
		t.Skip("package source without workflows")
	}
	if _, err := os.Stat(filepath.Join(root, ".github/workflows/schedules.yml")); err != nil {
		t.Fatal(err)
	}
	w := ciWorkflowRead(t, ".github/workflows/schedules.yml")
	ciWorkflowContains(t, "schedule trial", w.head, "concurrency:", "cancel-in-progress: false",
		"\n  pull_request:\n    paths:", "\n  workflow_dispatch:", "\npermissions:\n  contents: read\n")
	for _, path := range []string{"core/internal/schedule/**", "core/internal/cli/schedule*.go",
		"core/internal/cli/settings.go", "core/internal/shared/config/move*.go",
		"core/internal/shared/naming/**", "core/internal/ci/schedule_workflow_test.go", ".github/workflows/schedules.yml"} {
		if !strings.Contains(w.head, "      - '"+path+"'") {
			t.Errorf("trial misses %s", path)
		}
	}
	if len(w.jobs) != 1 {
		t.Fatal("expected one isolated trial job")
	}
	job := w.jobs["schedules"]
	ciWorkflowContains(t, "hosted schedule job", job,
		"go vet -tags=hosted_schedules ./internal/schedule", "gofmt -l internal/schedule/hosted*go",
		"runs-on: ubuntu-24.04", "github.event_name == 'workflow_dispatch' || github.event.pull_request.head.repo.full_name == github.repository",
		"RIMOKON_TRIAL_RUNNER: ${{ runner.environment }}", `BEAM_NO_DISCOVERY: "1"`,
		`RIMOKON_SCHEDULE_TRIAL: "1"`, `CGO_ENABLED=0 go build -trimpath -o "$RUNNER_TEMP/rimokon" ./cmd/rimokon`,
		`go test -race -tags=hosted_schedules -count=1 -timeout=8m -v ./internal/schedule -run '^TestHostedSchedules$'`,
		`grep -Eq '^--- PASS: TestHostedSchedules \(`)
	for _, forbidden := range []string{"pull_request_target:", "continue-on-error:", "self-hosted", "GITHUB_ACTIONS:", "GITHUB_JOB:", "sudo "} {
		if strings.Contains(w.raw, forbidden) {
			t.Errorf("unsafe hosted trial directive %q", forbidden)
		}
	}
	for _, action := range []string{"actions/checkout", "actions/setup-go"} {
		if !regexp.MustCompile(`(?m)^      - uses: ` + action + `@[0-9a-f]{40}( |$)`).MatchString(job) {
			t.Errorf("pin %s by commit", action)
		}
	}
}

func TestHostedScheduleWorkflowOnAMac(t *testing.T) {
	root := packagingRoot(t)
	if _, err := os.Stat(filepath.Join(root, ".github/workflows")); os.IsNotExist(err) {
		t.Skip("package source without workflows")
	}
	w := ciWorkflowRead(t, ".github/workflows/schedules-mac.yml")
	ciWorkflowContains(t, "schedule trial on a Mac", w.head, "concurrency:", "cancel-in-progress: false",
		"\n  workflow_dispatch:", "\npermissions:\n  contents: read\n",
		// Only what's the Mac's own: its minutes are few
		"\n  pull_request:\n    paths:\n      - 'core/internal/schedule/launchd*.go'\n      - 'core/internal/schedule/hosted_darwin_test.go'\n      - '.github/workflows/schedules-mac.yml'\n\n")
	if len(w.jobs) != 1 {
		t.Fatal("expected one isolated trial job")
	}
	job := w.jobs["schedules-mac"]
	ciWorkflowContains(t, "hosted schedule job on a Mac", job, "runs-on: macos-latest", "timeout-minutes: 15",
		"github.event_name == 'workflow_dispatch' || github.event.pull_request.head.repo.full_name == github.repository",
		"RIMOKON_TRIAL_RUNNER: ${{ runner.environment }}", `BEAM_NO_DISCOVERY: "1"`, `RIMOKON_SCHEDULE_TRIAL: "1"`,
		"go vet -tags=hosted_schedules ./internal/schedule",
		`go test -tags=hosted_schedules -count=1 -timeout=9m -v ./internal/schedule -run '^TestHostedSchedulesOnAMac$'`,
		`grep -Eq '^--- PASS: TestHostedSchedulesOnAMac \(`)
	for _, forbidden := range []string{"pull_request_target:", "continue-on-error:", "self-hosted", "GITHUB_ACTIONS:", "GITHUB_JOB:", "sudo "} {
		if strings.Contains(w.raw, forbidden) {
			t.Errorf("unsafe hosted trial directive %q", forbidden)
		}
	}
	for _, action := range []string{"actions/checkout", "actions/setup-go"} {
		if !regexp.MustCompile(`(?m)^      - uses: ` + action + `@[0-9a-f]{40}( |$)`).MatchString(job) {
			t.Errorf("pin %s by commit", action)
		}
	}
}
