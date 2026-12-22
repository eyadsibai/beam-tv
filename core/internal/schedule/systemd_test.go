package schedule

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSystemdRecurringTimer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux scheduler")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	t.Setenv("BEAM_SECRET", "never-persist-me")
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(home, "systemctl.log")
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$HOME/systemctl.log\"\nif [ \"$2\" = show ]; then printf '%s\\n' \"$XDG_STATE_HOME/beam/schedule/beam-schedule.timer\"; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	dir := filepath.Join(home, "state", "beam", "schedule")
	launcher := filepath.Join(home, "beam % dollar $ path")
	if err := os.WriteFile(launcher, nil, 0700); err != nil {
		t.Fatal(err)
	}
	s := Systemd{Dir: dir, Launcher: launcher}
	if err := s.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	timer, _ := os.ReadFile(filepath.Join(dir, "beam-schedule.timer"))
	service, _ := os.ReadFile(filepath.Join(dir, "beam-schedule.service"))
	calls, _ := os.ReadFile(log)
	for _, want := range []string{"OnCalendar=*-*-* *:*:00", "AccuracySec=1s", "Persistent=false", "WakeSystem=false", "WantedBy=timers.target"} {
		if !strings.Contains(string(timer), want) {
			t.Errorf("missing %q in timer", want)
		}
	}
	for _, want := range []string{"Type=oneshot", "ExecStart=:\"", "beam %% dollar $ path\" schedule --worker", "XDG_STATE_HOME=", "BEAM_NO_DISCOVERY=1"} {
		if !strings.Contains(string(service), want) {
			t.Errorf("missing %q in service", want)
		}
	}
	if strings.Contains(string(service), "never-persist-me") {
		t.Fatal("secret passed to service")
	}
	if !strings.Contains(string(calls), "--user\nlink\n") || !strings.Contains(string(calls), "--user\nenable\n--now\n"+filepath.Join(dir, "beam-schedule.timer")+"\n") {
		t.Fatalf("systemctl calls %q", calls)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls, _ = os.ReadFile(log)
	if !strings.Contains(string(calls), "--user\ndisable\n--now\nbeam-schedule.timer\n") {
		t.Fatalf("stop calls %q", calls)
	}
}

func TestSystemdRefusesAnotherUnit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux scheduler")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "beam-schedule.service")
	if err := os.WriteFile(p, []byte("my unit"), 0600); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(dir, "beam")
	if err := os.WriteFile(launcher, nil, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir) // no real systemctl may run
	if err := (Systemd{Dir: dir, Launcher: launcher}).Install(context.Background()); err == nil {
		t.Fatal("replaced foreign unit")
	}
	data, _ := os.ReadFile(p)
	if string(data) != "my unit" {
		t.Fatal("foreign unit changed")
	}
}

func TestStopRefusesForeignTimer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux timer")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "beam-schedule.timer"), []byte(timerUnit), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\nif [ \"$2\" = show ]; then printf '%s\\n' /another/unit; else printf called > \"$HOME/stopped\"; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := (Systemd{Dir: dir}).Stop(context.Background()); err == nil {
		t.Fatal("stopped a timer belonging elsewhere")
	}
	if _, err := os.Stat(filepath.Join(dir, "stopped")); !os.IsNotExist(err) {
		t.Fatal("stop reached foreign timer")
	}
}

func TestSchedule726SpecialLauncherPassesSystemdParser(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux systemd parser")
	}
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("systemd-analyze unavailable")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	launcher := filepath.Join(dir, `beam "quoted" \path % $ ;`)
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	unit, err := (Systemd{Dir: dir, Launcher: launcher}).serviceUnit()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "beam-schedule.service")
	if err := os.WriteFile(path, []byte(unit), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), analyze, "verify", "--man=no", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated service rejected by real parser: %v\n%s", err, out)
	}
}

func TestSchedule726RemovalRefusesForeignServiceBeforeDisablingTimer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux systemd units")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	for name, text := range map[string]string{"beam-schedule.timer": timerUnit, "beam-schedule.service": generated + "[Service]\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	foreign := filepath.Join(dir, "foreign.service")
	if err := os.WriteFile(foreign, []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
if [ "$2" = show ]; then
  case "$5" in
    beam-schedule.timer) printf '%s\n' "$HOME/beam-schedule.timer" ;;
    beam-schedule.service) printf '%s\n' "$HOME/foreign.service" ;;
  esac
else
  printf called > "$HOME/changed"
fi
`
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (Systemd{Dir: dir}).Remove(t.Context()); !errors.Is(err, ErrForeignTimer) {
		t.Fatalf("foreign service: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "changed")); !os.IsNotExist(err) {
		t.Fatal("systemctl mutated units before checking ownership")
	}
	for _, name := range []string{"beam-schedule.timer", "beam-schedule.service", "foreign.service"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}
