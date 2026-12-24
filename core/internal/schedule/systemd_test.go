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
	"time"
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
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$HOME/systemctl.log\"\nif [ \"$2\" = show ]; then printf '%s\\n' \"$XDG_STATE_HOME/beam/schedule/rimokon-schedule.timer\"; fi\n"), 0700); err != nil {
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
	timer, _ := os.ReadFile(filepath.Join(dir, "rimokon-schedule.timer"))
	service, _ := os.ReadFile(filepath.Join(dir, "rimokon-schedule.service"))
	calls, _ := os.ReadFile(log)
	for _, want := range []string{"OnCalendar=*-*-* *:*:00", "AccuracySec=1s", "Persistent=false", "WakeSystem=false", "WantedBy=timers.target"} {
		if !strings.Contains(string(timer), want) {
			t.Errorf("missing %q in timer", want)
		}
	}
	for _, want := range []string{"Type=oneshot", "ExecStart=:\"", "beam %% dollar $ path\" --sleep-timer schedule-worker", "XDG_STATE_HOME=", "BEAM_NO_DISCOVERY=1"} {
		if !strings.Contains(string(service), want) {
			t.Errorf("missing %q in service", want)
		}
	}
	if strings.Contains(string(service), "never-persist-me") {
		t.Fatal("secret passed to service")
	}
	if !strings.Contains(string(calls), "--user\nlink\n") || !strings.Contains(string(calls), "--user\nenable\n--now\n"+filepath.Join(dir, "rimokon-schedule.timer")+"\n") {
		t.Fatalf("systemctl calls %q", calls)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls, _ = os.ReadFile(log)
	if !strings.Contains(string(calls), "--user\nstop\nrimokon-schedule.timer\n--user\ndisable\nrimokon-schedule.timer\n") {
		t.Fatalf("stop calls %q", calls)
	}
}

func TestSystemdRefusesAnotherUnit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux scheduler")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "rimokon-schedule.service")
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
	if err := os.WriteFile(filepath.Join(dir, "rimokon-schedule.timer"), []byte(timerUnit), 0600); err != nil {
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

func TestSystemdDoesNotReplaceBoundProfile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux scheduler")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "first"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	t.Setenv("PATH", home)
	if err := os.WriteFile(filepath.Join(home, "systemctl"), []byte("#!/bin/sh\nprintf '%s\n' \"$*\" >> \"$HOME/calls\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(home, "beam")
	if err := os.WriteFile(launcher, nil, 0700); err != nil {
		t.Fatal(err)
	}
	s := Systemd{Dir: filepath.Join(home, "state", "beam", "schedule"), Launcher: launcher}
	store := Store{Dir: s.Dir}
	rule, _ := ParseRule("daily", "23:00", "UTC")
	add := func() error {
		_, err := store.Add(t.Context(), rule, examplePlan(), time.Now(), func() error { return s.Install(t.Context()) })
		return err
	}
	if err := add(); err != nil {
		t.Fatal(err)
	}
	if err := add(); err != nil {
		t.Fatalf("same profile could not add another schedule: %v", err)
	}
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(alias, "first"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(alias, "state"))
	if err := s.Install(t.Context()); err != nil {
		t.Fatalf("same profile via a link rejected: %v", err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "first"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	service := filepath.Join(s.Dir, "rimokon-schedule.service")
	before, err := os.ReadFile(service)
	if err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(home, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "second"))
	if err := add(); err == nil || !strings.Contains(err.Error(), "another") {
		t.Fatalf("another settings profile should be refused: %v", err)
	}
	// The state folder is part of the worker binding too, even when the
	// selected schedule directory is the same.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "first"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "other-state"))
	if err := add(); err == nil || !strings.Contains(err.Error(), "another") {
		t.Fatalf("another state profile should be refused: %v", err)
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "second"))
	after, err := os.ReadFile(service)
	if err != nil || string(after) != string(before) {
		t.Fatal("existing worker profile was overwritten")
	}
	afterCalls, err := os.ReadFile(filepath.Join(home, "calls"))
	if err != nil || string(afterCalls) != string(calls) {
		t.Fatal("incompatible profile changed systemd")
	}
	rows, err := store.List(t.Context())
	if err != nil || len(rows) != 2 || !rows[0].Enabled || !rows[1].Enabled {
		t.Fatal("incompatible profile changed saved schedules")
	}
	// If the former unit's binding is ambiguous, it must not authorize a
	// different profile by selecting just its final assignment.
	second, err := quoteSystemd("XDG_CONFIG_HOME=" + filepath.Join(home, "second"))
	if err != nil {
		t.Fatal(err)
	}
	ambiguous := string(before) + "Environment=" + second + "\n"
	if err := os.WriteFile(service, []byte(ambiguous), 0600); err != nil {
		t.Fatal(err)
	}
	if err := add(); err == nil {
		t.Fatal("ambiguous worker binding allowed another profile")
	}
	if after, err := os.ReadFile(service); err != nil || string(after) != ambiguous {
		t.Fatal("ambiguous worker binding was overwritten")
	}
	if err := os.Remove(service); err != nil {
		t.Fatal(err)
	}
	if err := add(); err == nil {
		t.Fatal("active schedules with a missing service were rebound to another profile")
	}
	if _, err := os.Stat(service); !os.IsNotExist(err) {
		t.Fatal("a missing unverified worker binding was recreated")
	}
}

func TestStopUsingMissingFragmentWithLinkedStateParent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux scheduler")
	}
	home := t.TempDir()
	real := filepath.Join(home, "real-state")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "state")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(real, "beam", "schedule", "rimokon-schedule.timer")
	s := Systemd{Dir: filepath.Join(link, "beam", "schedule")}
	for _, tc := range []struct {
		name, fragment string
		foreign        bool
	}{
		{"same missing location", own, false},
		{"other missing location", filepath.Join(home, "other", "beam", "schedule", "rimokon-schedule.timer"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := s.StopUsing(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
				calls++
				if len(args) < 2 || args[1] != "show" {
					t.Fatal("tried to stop an unverified loaded timer")
				}
				return []byte(tc.fragment + "\n"), nil
			})
			if err == nil || errors.Is(err, ErrForeignTimer) != tc.foreign || calls != 1 {
				t.Fatalf("wrong ownership classification: %v, calls=%d", err, calls)
			}
		})
	}
}

// The settings and learned-state folders identify the store. Launcher and PATH
// are refreshed when another schedule is added, and an inactive store can be reused.
func TestSystemdRefreshesWorkerOrRebindsInactiveStore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux scheduler")
	}
	for _, name := range []string{"path changed", "launcher moved", "disabled records", "all records removed"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, `first %% "profile"\settings`))
			t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
			t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
			t.Setenv("PATH", home)
			const manager = `#!/bin/sh
if [ "$2" = show ]; then
	printf '%s\n' "$XDG_STATE_HOME/beam/schedule/rimokon-schedule.timer"
elif [ "$2" = daemon-reload ]; then
	while IFS= read -r line; do printf '%s\n' "$line"; done < "$XDG_STATE_HOME/beam/schedule/rimokon-schedule.service" > "$HOME/reloaded"
fi
`
			if err := os.WriteFile(filepath.Join(home, "systemctl"), []byte(manager), 0700); err != nil {
				t.Fatal(err)
			}
			launcher := filepath.Join(home, "beam")
			if err := os.WriteFile(launcher, nil, 0700); err != nil {
				t.Fatal(err)
			}
			timer := Systemd{Dir: filepath.Join(home, "state", "beam", "schedule"), Launcher: launcher}
			store := Store{Dir: timer.Dir}
			rule, _ := ParseRule("daily", "23:00", "UTC")
			add := func() Record {
				t.Helper()
				record, err := store.Add(t.Context(), rule, examplePlan(), time.Now(), func() error { return timer.Install(t.Context()) })
				if err != nil {
					t.Fatalf("couldn't add schedule: %v", err)
				}
				return record
			}
			first := add()
			switch name {
			case "path changed":
				t.Setenv("PATH", filepath.Join(home, "venv")+string(os.PathListSeparator)+home)
			case "launcher moved":
				timer.Launcher = filepath.Join(home, "moved beam")
				if err := os.Rename(launcher, timer.Launcher); err != nil {
					t.Fatal(err)
				}
			case "disabled records", "all records removed":
				if err := store.Change(t.Context(), first.ID, name == "all records removed", func(bool) error { return timer.Stop(t.Context()) }); err != nil {
					t.Fatal(err)
				}
				t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "second"))
			}
			second := add()
			path := filepath.Join(timer.Dir, "rimokon-schedule.service")
			got, err := os.ReadFile(path)
			want, unitErr := timer.serviceUnit()
			if err != nil || unitErr != nil || string(got) != want {
				t.Fatalf("worker service did not refresh: %v %v", err, unitErr)
			}
			if loaded, err := os.ReadFile(filepath.Join(home, "reloaded")); err != nil || string(loaded) != want {
				t.Fatal("systemd did not reload the refreshed worker")
			}
			rows, err := store.List(t.Context())
			if err != nil || len(rows) == 0 || rows[len(rows)-1].ID != second.ID || !rows[len(rows)-1].Enabled {
				t.Fatalf("new schedule was not armed: %+v %v", rows, err)
			}
			if name == "all records removed" {
				if len(rows) != 1 {
					t.Fatal("removed records were restored")
				}
			} else if len(rows) != 2 || rows[0].ID != first.ID || rows[0].Enabled != (name != "disabled records") {
				t.Fatal("refresh changed the existing schedule's state")
			}
		})
	}
}

// Only a single generated quoted assignment establishes each binding. An
// alternate shell-like quoting form must not hide another systemd assignment.
func TestWorkerFoldersRefusesAmbiguousEnvironment(t *testing.T) {
	home := t.TempDir()
	settings, state := filepath.Join(home, `settings %% "profile"\path`), filepath.Join(home, "state")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", settings)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	t.Setenv("PATH", home)
	launcher := filepath.Join(home, `beam %"moved"\binary`)
	if err := os.WriteFile(launcher, nil, 0700); err != nil {
		t.Fatal(err)
	}
	base, err := (Systemd{Launcher: launcher}).serviceUnit()
	if err != nil {
		t.Fatal(err)
	}
	if folders, ok := workerFolders(base); !ok || folders != [2]string{settings, state} {
		t.Fatalf("generated binding not preserved: %v", folders)
	}
	pathWord, err := quoteSystemd("PATH=" + home)
	if err != nil {
		t.Fatal(err)
	}
	pathLine := "Environment=" + pathWord + "\n"
	const noDiscovery = "Environment=\"BEAM_NO_DISCOVERY=1\"\n"
	for _, tc := range []struct {
		name, unit string
	}{
		{"alternate quoting", strings.Replace(base, pathLine, "Environment=`PATH=/bin XDG_CONFIG_HOME=/other`\n", 1)},
		{"unquoted assignment", base + "Environment=XDG_CONFIG_HOME=/other\n"},
		{"external file", base + "EnvironmentFile=/other\n"},
		{"unset", base + "UnsetEnvironment=XDG_CONFIG_HOME\n"},
		{"duplicate config", base + "Environment=\"XDG_CONFIG_HOME=/other\"\n"},
		{"duplicate path", base + "Environment=\"PATH=/other\"\n"},
		{"unknown variable", base + "Environment=\"UNKNOWN=/other\"\n"},
		{"discovery enabled", strings.Replace(base, noDiscovery, "Environment=\"BEAM_NO_DISCOVERY=0\"\n", 1)},
		{"discovery omitted", strings.Replace(base, noDiscovery, "", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := workerFolders(tc.unit); ok {
				t.Fatal("accepted an unverified environment directive")
			}
		})
	}
}

func TestSystemdRefusesUnverifiedWorkerBinding(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux scheduler")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "selected"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	t.Setenv("PATH", home)
	if err := os.WriteFile(filepath.Join(home, "systemctl"), []byte("#!/bin/sh\nprintf 'call\\n' >> \"$HOME/calls\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(home, "beam")
	if err := os.WriteFile(launcher, nil, 0700); err != nil {
		t.Fatal(err)
	}
	svc := Systemd{Dir: filepath.Join(home, "state", "beam", "schedule"), Launcher: launcher}
	store := Store{Dir: svc.Dir}
	rule, err := ParseRule("daily", "23:00", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	add := func() error {
		_, err := store.Add(t.Context(), rule, examplePlan(), time.Now(), func() error { return svc.Install(t.Context()) })
		return err
	}
	if err := add(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(svc.Dir, "rimokon-schedule.service")
	prior, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var configLine string
	for _, line := range strings.Split(string(prior), "\n") {
		if strings.HasPrefix(line, `Environment="XDG_CONFIG_HOME=`) {
			configLine = line + "\n"
			break
		}
	}
	if configLine == "" {
		t.Fatal("no config assignment")
	}
	// Systemd ignores Environment in [Unit] and other sections, and
	// continuations can turn a seemingly separate assignment into part of
	// a different directive. A refresh must not guess the active binding.
	withoutConfig := strings.Replace(string(prior), configLine, "", 1)
	beforeCalls, err := os.ReadFile(filepath.Join(home, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home+string(os.PathListSeparator)+filepath.Join(home, "venv"))
	cases := []struct {
		name, unit string
	}{
		{"unit section", strings.Replace(withoutConfig, "[Unit]\n", "[Unit]\n"+configLine, 1)},
		{"unknown section", withoutConfig + "[Other]\n" + configLine},
		{"malformed section", strings.Replace(string(prior), "[Service]", "[Service", 1)},
		{"repeated service section", withoutConfig + "[Service]\n" + configLine},
		{"continued directive", strings.Replace(string(prior), configLine, "Description=continued \\\n"+configLine, 1)},
		{"reset", string(prior) + "Environment=\n"},
		{"external file", string(prior) + "EnvironmentFile=/other\n"},
		{"unset", string(prior) + "UnsetEnvironment=XDG_CONFIG_HOME\n"},
	}
	for _, tc := range cases {
		if !t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.unit), 0600); err != nil {
				t.Fatal(err)
			}
			if err := add(); err == nil {
				t.Fatal("active schedules were rebound from an unverified settings folder")
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != tc.unit {
				t.Fatal("unverified service replaced")
			}
			afterCalls, err := os.ReadFile(filepath.Join(home, "calls"))
			if err != nil || string(afterCalls) != string(beforeCalls) {
				t.Fatal("unverified service reloaded")
			}
			rows, err := store.List(t.Context())
			if err != nil || len(rows) != 1 || !rows[0].Enabled {
				t.Fatal("unverified worker changed saved schedules")
			}
		}) {
			return
		}
	}
}

func TestSpecialLauncherRetainsWorkerBinding(t *testing.T) {
	dir := t.TempDir()
	settings, state := filepath.Join(dir, "config"), filepath.Join(dir, "state")
	t.Setenv("XDG_CONFIG_HOME", settings)
	t.Setenv("XDG_STATE_HOME", state)
	launcher := filepath.Join(dir, `quoted "path" \dir`)
	if err := os.WriteFile(launcher, nil, 0700); err != nil {
		t.Fatal(err)
	}
	unit, err := (Systemd{Dir: dir, Launcher: launcher}).serviceUnit()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := workerFolders(unit); !ok || got != [2]string{settings, state} {
		t.Fatalf("special launcher lost its profile: %v %v", got, ok)
	}
	for _, other := range []string{"/usr/bin/env -i -- ", "/usr/bin/env -- FOO=1 ", "/usr/bin/env -- \"/tmp/other\" "} {
		if _, ok := workerFolders(strings.Replace(unit, "/usr/bin/env -- ", other, 1)); ok {
			t.Errorf("unexpected env invocation accepted: %s", other)
		}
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
	path := filepath.Join(dir, "rimokon-schedule.service")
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
	for name, text := range map[string]string{"rimokon-schedule.timer": timerUnit, "rimokon-schedule.service": generated + "[Service]\n"} {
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
    rimokon-schedule.timer) printf '%s\n' "$HOME/rimokon-schedule.timer" ;;
    rimokon-schedule.service) printf '%s\n' "$HOME/foreign.service" ;;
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
	for _, name := range []string{"rimokon-schedule.timer", "rimokon-schedule.service", "foreign.service"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// A linked timer that loses its fragment while active can remain in
// "not-found failed failed" after disable --now reloads the manager.
func TestStopUsingStopsBeforeUnlinking(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux timer")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "rimokon-schedule.timer")
	if err := os.WriteFile(path, []byte(timerUnit), 0600); err != nil {
		t.Fatal(err)
	}
	for _, fail := range []string{"", "stop", "disable"} {
		t.Run("failure="+fail, func(t *testing.T) {
			active, linked := true, true
			err := (Systemd{Dir: dir}).StopUsing(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
				switch strings.Join(args, " ") {
				case "--user show --property=FragmentPath --value rimokon-schedule.timer":
					return []byte(path), nil
				case "--user stop rimokon-schedule.timer":
					if !linked {
						t.Fatal("timer unlinked before stop")
					}
					if fail == "stop" {
						return nil, errors.New("busy")
					}
					active = false
				case "--user disable rimokon-schedule.timer":
					if active {
						t.Fatal("manager would reload with an active timer and a missing fragment")
					}
					if fail == "disable" {
						return nil, errors.New("read-only")
					}
					linked = false
				default:
					t.Fatalf("unexpected command %q while active=%v linked=%v", args, active, linked)
				}
				return nil, nil
			})
			if (err != nil) != (fail != "") || active != (fail == "stop") || linked != (fail != "") {
				t.Errorf("after %s: active=%v linked=%v err=%v", fail, active, linked, err)
			}
		})
	}
}
