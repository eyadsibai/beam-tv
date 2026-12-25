//go:build hosted_schedules

package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

const (
	trialService = "rimokon-schedule.service"
	trialTimer   = "rimokon-schedule.timer"
)

type scheduleTrial struct {
	t                *testing.T
	bin, home, units string
}

// This is the only entry to the live user manager. No manager command,
// including a read or cleanup, is allowed before the hosted job checks.
func TestHostedSchedules(t *testing.T) {
	bin, err := trialExecutable(os.Getenv, "Linux", "schedules")
	if err != nil {
		t.Fatal("schedule trial requires the dedicated GitHub-hosted Linux job and its built executable")
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	run := fmt.Sprintf("/run/user/%d", os.Getuid())
	if st, err := os.Stat(filepath.Join(run, "bus")); err != nil || st.Mode()&os.ModeSocket == 0 {
		t.Fatal("hosted runner has no systemd user bus")
	}
	h := &scheduleTrial{t: t, bin: bin, home: t.TempDir(), units: filepath.Join(userHome, ".config/systemd/user")}
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(run, "bus"))
	for name, sub := range map[string]string{"HOME": "", "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_CACHE_HOME": "cache", "XDG_DATA_HOME": "data"} {
		t.Setenv(name, filepath.Join(h.home, sub))
	}
	t.Setenv("RIMOKON_NO_DISCOVERY", "1")
	t.Setenv("PATH", "/usr/bin:/bin")
	for _, dir := range []string{"config", "state", "cache"} {
		if err := os.MkdirAll(filepath.Join(h.home, dir, "beam"), 0700); err != nil {
			t.Fatal(err)
		}
	}

	// Only this fixture's volume writes count. For the same-minute pair
	// observe the prior completion while the second request is in flight.
	var mu sync.Mutex
	var effects []string
	tv, err := dlna.Start(dlna.Options{AfterSOAP: func(action, body string) {
		if action != "SetVolume" {
			return
		}
		v := simkit.Arg(body, "DesiredVolume")
		mu.Lock()
		defer mu.Unlock()
		effects = append(effects, v)
		t.Logf("TV volume %s at %s UTC", v, time.Now().UTC().Format("15:04:05.000"))
		if v == "24" {
			t.Error("the missed action reached the TV")
		}
		if v == "23" {
			rows, err := UserStore().read()
			if err != nil || len(rows) < 3 || rows[1].LastResult != "succeeded" || rows[2].LastResult != "claimed" {
				t.Error("second same-minute action started before the first finished")
			}
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tv.Close() })
	if !net.ParseIP(tv.Host()).IsLoopback() {
		t.Fatal("simulator is not on loopback")
	}
	cfg := fmt.Sprintf("default = 'trial'\n[tv.trial]\nkind = 'dlna'\nhost = '%s'\n", tv.Host())
	if err := os.WriteFile(filepath.Join(h.home, "config/beam/config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	h.assertEmpty()
	t.Cleanup(h.cleanup)
	// Never schedule into the last few seconds of the current minute.
	next := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	if time.Until(next) < 20*time.Second {
		time.Sleep(time.Until(next.Add(time.Second)))
		next = next.Add(time.Minute)
	}
	add := func(minute int, level string) {
		due := next.Add(time.Duration(minute) * time.Minute)
		h.cli("schedule", "add", "daily", due.Format("15:04"), "--zone", "UTC", "-t", "=trial", "vol", level)
		if time.Now().After(due) {
			t.Fatal("missed setup window")
		}
	}
	check := func(minute int, want ...string) {
		t.Helper()
		due := next.Add(time.Duration(minute) * time.Minute)
		time.Sleep(time.Until(due))
		for {
			mu.Lock()
			got := slices.Clone(effects)
			mu.Unlock()
			if len(got) >= len(want) && h.property(trialService, "ActiveState") == "inactive" {
				if !slices.Equal(got, want) {
					t.Fatalf("volume writes %v, want %v", got, want)
				}
				break
			}
			if time.Now().After(due.Add(30 * time.Second)) {
				t.Fatalf("timer did not complete, writes %v, service %s, schedules %s", got, h.property(trialService, "Result"), h.cli("schedule", "list", "--json"))
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	add(0, "21")
	h.enabled()
	check(0, "21")
	h.results("succeeded")
	t.Log("timer delivered one action on the next minute")
	add(1, "22")
	add(1, "23")
	add(2, "24")
	add(4, "25")
	h.cli("settings", "move")
	if !strings.Contains(h.cli("settings", "move"), "nothing to move") {
		t.Fatal("move was not idempotent")
	}
	for _, name := range []string{"config", "state"} {
		if info, err := os.Lstat(filepath.Join(h.home, name, "beam")); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s was not moved", name)
		}
	}
	h.enabled()
	check(1, "21", "22", "23")
	h.results("succeeded", "succeeded", "succeeded", "", "")
	t.Log("two actions completed in order after moving the enabled schedule")

	// Restart beyond the missed minute's grace period. Some managers
	// immediately fire on restart. Leave that minute free of actions,
	// then witness the later tick so a dead timer cannot pass.
	h.ctl("stop", trialTimer)
	missed := next.Add(2 * time.Minute)
	if !time.Now().Before(missed) || h.property(trialTimer, "ActiveState") != "inactive" {
		t.Fatal("timer was not stopped before the missed minute")
	}
	time.Sleep(time.Until(missed.Add(trialRestartDelay)))
	h.results("succeeded", "succeeded", "succeeded", "", "")
	h.ctl("start", trialTimer)
	h.enabled()
	check(4, "21", "22", "23", "25")
	ids := h.results("succeeded", "succeeded", "succeeded", "", "succeeded")
	t.Log("no replay of the missed minute after restart")
	for _, id := range ids {
		h.cli("schedule", "disable", id)
	}
	if state := h.property(trialTimer, "ActiveState"); state != "inactive" || h.property(trialTimer, "UnitFileState") == "enabled" {
		t.Fatalf("timer must be inactive and disabled after disabling all schedules, got %s: %s", state, h.ctl("list-units", "--all", "--no-legend", "--plain", "--full", trialTimer))
	}
	for _, id := range ids {
		h.cli("schedule", "remove", id)
	}
	h.results()
	h.assertEmpty()
	h.foreignUnit()
	t.Log("disable, removal and foreign unit checks passed")
}

func (h *scheduleTrial) run(program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = time.Second
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s %v: %w: %s", filepath.Base(program), args, err, errs.String())
	}
	return strings.TrimSpace(out.String()), nil
}

func (h *scheduleTrial) cli(args ...string) string {
	h.t.Helper()
	out, err := h.run(h.bin, args...)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *scheduleTrial) ctl(args ...string) string {
	h.t.Helper()
	out, err := h.run("/usr/bin/systemctl", append([]string{"--user", "--no-pager"}, args...)...)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *scheduleTrial) property(unit, prop string) string {
	return h.ctl("show", "--property="+prop, "--value", unit)
}

func (h *scheduleTrial) enabled() {
	h.t.Helper()
	if h.ctl("is-enabled", trialTimer) != "enabled" || h.ctl("is-active", trialTimer) != "active" {
		h.t.Fatal("expected an enabled, active user timer")
	}
}

func (h *scheduleTrial) results(want ...string) []string {
	h.t.Helper()
	var rows []struct {
		ID     string
		Result string `json:"last_result"`
	}
	text := h.cli("schedule", "list", "--json")
	if err := json.Unmarshal([]byte(text), &rows); err != nil || len(rows) != len(want) {
		h.t.Fatalf("unexpected schedule list: %s", text)
	}
	var ids []string
	for i, row := range rows {
		if row.ID == "" || row.Result != want[i] {
			h.t.Fatalf("schedule %d has result %q, want %q", i, row.Result, want[i])
		}
		ids = append(ids, row.ID)
	}
	return ids
}

// systemctl --user link writes through the manager. Its home is the
// runner's, even when Rimokon's HOME and XDG_CONFIG_HOME are private.
func (h *scheduleTrial) assertEmpty() {
	h.t.Helper()
	for _, root := range []string{h.units, filepath.Join(h.home, "config/systemd/user"), filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "systemd/user")} {
		for _, rel := range []string{trialService, trialTimer, "timers.target.wants/" + trialTimer} {
			path := filepath.Join(root, rel)
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				h.t.Fatalf("unexpected user unit or link at %s: %v", path, err)
			}
		}
	}
	for _, op := range []string{"list-unit-files", "list-units", "list-jobs"} {
		deadline := time.Now().Add(3 * time.Second)
		for {
			out := h.ctl(op, "--all", "--no-legend", "--plain", "--full")
			settling := false
			for _, row := range strings.Split(out, "\n") {
				if !strings.Contains(row, trialService) && !strings.Contains(row, trialTimer) {
					continue
				}
				h.t.Logf("%s: %s", op, row)
				if op != "list-units" || !settlingTrialUnit(row) || !time.Now().Before(deadline) {
					h.t.Fatalf("unexpected schedule entry in %s: %s", op, row)
				}
				settling = true
			}
			if !settling {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
}

// Only after a clean preflight. A failure must not leave the timer running,
// nor should a cleanup mistake another job's files for this fixture's.
func (h *scheduleTrial) cleanup() {
	for _, unit := range []string{trialTimer, trialService} {
		fragment, err := h.run("/usr/bin/systemctl", "--user", "show", "--property=FragmentPath", "--value", unit)
		if err != nil {
			h.t.Error(err)
			continue
		}
		if fragment == "" {
			continue
		}
		path, err := filepath.EvalSymlinks(fragment)
		if err != nil || !strings.HasPrefix(path, h.home+string(os.PathSeparator)) {
			h.t.Errorf("unrecognized %s, refusing cleanup", unit)
			continue
		}
		if _, err := h.run("/usr/bin/systemctl", "--user", "stop", unit); err != nil {
			h.t.Error(err)
			continue
		}
		if _, err := h.run("/usr/bin/systemctl", "--user", "disable", unit); err != nil {
			h.t.Error(err)
		}
	}
	h.ctl("daemon-reload")
	h.assertEmpty()
	h.t.Log("no schedule units, links or jobs remain")
}

func (h *scheduleTrial) foreignUnit() {
	h.t.Helper()
	const content = "[Service]\nType=oneshot\nExecStart=/usr/bin/true\n"
	path := filepath.Join(h.home, trialService)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		h.t.Fatal(err)
	}
	h.ctl("link", path)
	h.ctl("daemon-reload")
	linked := func() bool {
		fragment, err := filepath.EvalSymlinks(h.property(trialService, "FragmentPath"))
		return err == nil && fragment == path
	}
	if !linked() {
		h.t.Fatal("foreign fixture was not linked")
	}
	if _, err := h.run(h.bin, "schedule", "add", "daily", "12:00", "--zone", "UTC", "-t", "=trial", "vol", "26"); err == nil {
		h.t.Fatal("accepted another service with the same name")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != content || !linked() {
		h.t.Fatal("replaced the user's service")
	}
	h.results()
}
