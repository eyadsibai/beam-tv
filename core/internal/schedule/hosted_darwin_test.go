//go:build hosted_schedules

package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

type macTrial struct {
	t         *testing.T
	bin, home string
}

// This is the only entry to a real launchd. Nothing is asked of launchctl, not even what's loaded, before
// the hosted job checks. The agent's file is in the test's own home folder.
func TestHostedSchedulesOnAMac(t *testing.T) {
	bin, err := trialExecutable(os.Getenv, "macOS", "schedules-mac")
	if err != nil {
		t.Fatal("schedule trial requires the dedicated GitHub-hosted Mac job and its built executable")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &macTrial{t: t, bin: bin, home: home}
	for name, value := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"), "XDG_STATE_HOME": filepath.Join(home, "state"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": "", "RIMOKON_NO_DISCOVERY": "1", "PATH": "/usr/bin:/bin:/usr/sbin:/sbin"} {
		t.Setenv(name, value)
	}
	var mu sync.Mutex
	var effects []string
	tv, err := dlna.Start(dlna.Options{AfterSOAP: func(action, body string) {
		if action != "SetVolume" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		effects = append(effects, simkit.Arg(body, "DesiredVolume"))
		t.Logf("TV volume %s at %s UTC", effects[len(effects)-1], time.Now().UTC().Format("15:04:05.000"))
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tv.Close() })
	config := func(name string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Join(home, "config/rimokon"), 0o700), os.WriteFile(filepath.Join(home, "config/rimokon/config.toml"),
			[]byte(fmt.Sprintf("default = '%s'\n[tv.%s]\nkind = 'dlna'\nhost = '%s'\n", name, name, tv.Host())), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	config("trial")
	if path := h.loaded(); path != "" {
		t.Fatalf("an agent is loaded already, from %s", path)
	}
	t.Cleanup(func() {
		if h.loaded() == h.plist() {
			h.run("/bin/launchctl", "bootout", job())
		}
	})

	next := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	if time.Until(next) < 20*time.Second { // never into the last few seconds of a minute
		time.Sleep(time.Until(next.Add(time.Second)))
		next = next.Add(time.Minute)
	}
	add := func(minute int, name, level string) {
		t.Helper()
		due := next.Add(time.Duration(minute) * time.Minute)
		h.cli("schedule", "add", "daily", due.Format("15:04"), "--zone", "UTC", "-t", "="+name, "vol", level)
		if h.loaded() != h.plist() {
			t.Fatalf("launchd has %q", h.loaded())
		}
		if time.Now().After(due) {
			t.Fatal("missed setup window")
		}
	}
	check := func(minute int, want ...string) {
		t.Helper()
		due := next.Add(time.Duration(minute) * time.Minute)
		time.Sleep(time.Until(due))
		h.until(due.Add(40*time.Second), func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(effects) >= len(want)
		})
		time.Sleep(3 * time.Second) // for one too many
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(effects, want) {
			t.Fatalf("volume writes %v, want %v; %s", effects, want, h.cli("schedule", "list", "--json"))
		}
	}
	add(0, "trial", "21")
	check(0, "21")
	h.results("succeeded")
	t.Log("launchd delivered one action on the next minute")

	// The saved TV is another one now: the worker turns its schedule off, and takes the agent's file away
	// while it runs as that agent.
	config("other")
	h.until(next.Add(100*time.Second), func() bool { _, err := os.Lstat(h.plist()); return errors.Is(err, os.ErrNotExist) })
	if _, err := os.Lstat(h.plist()); err == nil {
		t.Fatalf("the idle worker left its agent for the next login: %s", h.cli("schedule", "list", "--json"))
	}
	add(3, "other", "22") // loads it afresh
	check(3, "21", "22")
	ids := h.results("needs review", "succeeded")
	t.Log("a worker with nothing to do cleaned up, and a new schedule ran")

	h.cli("schedule", "disable", ids[1])
	if path := h.loaded(); path != "" {
		t.Fatalf("%s is still loaded after disabling the last schedule", path)
	}
	for _, id := range ids {
		h.cli("schedule", "remove", id)
	}
	if out := h.cli("schedule", "list", "--json"); out != "[]" {
		t.Fatalf("left %s", out)
	}
	if left, _ := filepath.Glob(filepath.Join(home, "Library/LaunchAgents/*")); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

func (h *macTrial) plist() string {
	return filepath.Join(h.home, "Library/LaunchAgents", LaunchdLabel+".plist")
}

func (h *macTrial) until(end time.Time, ok func() bool) {
	for !ok() && time.Now().Before(end) {
		time.Sleep(250 * time.Millisecond)
	}
}

func (h *macTrial) run(program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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

func (h *macTrial) cli(args ...string) string {
	h.t.Helper()
	out, err := h.run(h.bin, args...)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// loaded is the file that launchd has the agent from, "" when it hasn't got it.
func (h *macTrial) loaded() string {
	h.t.Helper()
	out, err := h.run("/bin/launchctl", "print", job())
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 113 {
		return ""
	}
	if err != nil {
		h.t.Fatal(err)
	}
	for line := range strings.Lines(out) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "path = "); ok {
			return resolved(path)
		}
	}
	h.t.Fatalf("launchctl print says no path:\n%s", out)
	return ""
}

func (h *macTrial) results(want ...string) []string {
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
