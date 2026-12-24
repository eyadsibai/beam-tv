package schedule

import (
	"os"
	"path/filepath"
	"testing"
)

// Exercise the guard without ever connecting to a manager.
func TestScheduleTrialGuard(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "eyadsibai/rimokon", "GITHUB_JOB": "schedules",
		"RUNNER_OS": "Linux", "RIMOKON_TRIAL_RUNNER": "github-hosted", "RIMOKON_SCHEDULE_TRIAL": "1",
		"RUNNER_TEMP": dir, "BEAM_NO_DISCOVERY": "1",
	}
	allowed := func() bool {
		_, err := trialExecutable(func(key string) string { return env[key] })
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
func trialExecutable(get func(string) string) (string, error) {
	if get("RIMOKON_SCHEDULE_TRIAL") != "1" || get("RIMOKON_TRIAL_RUNNER") != "github-hosted" ||
		get("GITHUB_ACTIONS") != "true" || get("RUNNER_OS") != "Linux" ||
		get("GITHUB_JOB") != "schedules" || get("GITHUB_REPOSITORY") != "eyadsibai/rimokon" ||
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
