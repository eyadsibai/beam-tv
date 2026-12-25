package schedule

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise the guard without ever connecting to a manager.
func TestScheduleTrialGuard(t *testing.T) {
	for os, job := range map[string]string{"Linux": "schedules", "macOS": "schedules-mac"} {
		t.Run(os, func(t *testing.T) { trialGuard(t, os, job) })
	}
}

func trialGuard(t *testing.T, runnerOS, job string) {
	dir := t.TempDir()
	env := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "eyadsibai/rimokon", "GITHUB_JOB": job,
		"RUNNER_OS": runnerOS, "RIMOKON_TRIAL_RUNNER": "github-hosted", "RIMOKON_SCHEDULE_TRIAL": "1",
		"RUNNER_TEMP": dir, "BEAM_NO_DISCOVERY": "1",
	}
	allowed := func() bool {
		_, err := trialExecutable(func(key string) string { return env[key] }, runnerOS, job)
		return err == nil
	}
	if allowed() {
		t.Error("missing binary accepted")
	}
	bin := filepath.Join(dir, "rimokon")
	if err := os.WriteFile(bin, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if !allowed() {
		t.Fatal("hosted fixture refused")
	}
	for k, v := range env {
		env[k] = ""
		if allowed() {
			t.Errorf("accepted without %s", k)
		}
		env[k] = v
	}
	env["RIMOKON_TRIAL_RUNNER"] = "self-hosted"
	if allowed() {
		t.Error("accepted a self-hosted runner")
	}
	env["RIMOKON_TRIAL_RUNNER"] = "github-hosted"
	if err := os.Rename(bin, bin+".elsewhere"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin+".elsewhere", bin); err != nil {
		t.Fatal(err)
	}
	if allowed() {
		t.Fatal("followed a link instead of the runner-built binary")
	}
}

// Require a separate explicit opt-in even in CI. The real test also needs
// a build tag that ordinary local and CI test runs never set.
func trialExecutable(get func(string) string, runnerOS, job string) (string, error) {
	if get("RIMOKON_SCHEDULE_TRIAL") != "1" || get("RIMOKON_TRIAL_RUNNER") != "github-hosted" ||
		get("GITHUB_ACTIONS") != "true" || get("RUNNER_OS") != runnerOS ||
		get("GITHUB_JOB") != job || get("GITHUB_REPOSITORY") != "eyadsibai/rimokon" ||
		get("BEAM_NO_DISCOVERY") != "1" || !filepath.IsAbs(get("RUNNER_TEMP")) {
		return "", os.ErrPermission
	}
	bin := filepath.Join(get("RUNNER_TEMP"), "rimokon")
	st, err := os.Lstat(bin)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0100 == 0 {
		return "", os.ErrPermission
	}
	return bin, nil
}

func TestScheduleTrialLeftovers(t *testing.T) {
	for row, want := range map[string]bool{
		"rimokon-schedule.timer not-found inactive dead":               true,
		"rimokon-schedule.service not-found inactive dead description": true,
		"rimokon-schedule.timer loaded inactive dead":                  false,
		"rimokon-schedule.service loaded failed failed":                false,
		"rimokon-schedule.service not-found failed failed":             false,
		"rimokon-schedule.timer loaded active waiting":                 false,
		"rimokon-schedule.timer not-found inactive":                    false,
	} {
		if settlingTrialUnit(row) != want {
			t.Errorf("wrong settling decision for %q", row)
		}
	}
}

func TestScheduleTrialRestartsAfterGrace(t *testing.T) {
	r, err := ParseRule("daily", "12:00", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	due := instant("2026-12-24T12:00:00Z")
	if r.Due(due.Add(trialRestartDelay), due.Add(-time.Hour), "") != "" {
		t.Error("trial restart is still within the documented grace period")
	}
}

// The public promise allows 60 seconds of jitter. This fixed delay
// intentionally does not follow an accidental extension in the worker.
const trialRestartDelay = 65 * time.Second

func settlingTrialUnit(row string) bool {
	fields := strings.Fields(row)
	return len(fields) >= 4 && fields[1] == "not-found" && fields[2] == "inactive" && fields[3] == "dead"
}
