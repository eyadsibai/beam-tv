package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestScheduleSurvivesSettingsMove(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux timer")
	}
	for _, during := range []bool{false, true} {
		name := "before the minute"
		if during {
			name = "between claim and action"
		}
		t.Run(name, func(t *testing.T) {
			sound, err := sonos.Start(sonos.Options{Host: "127.0.0.82"})
			if err != nil {
				t.Fatal(err)
			}
			defer sound.Close()
			home, run := sleepHome(t, scheduleConfig)
			for _, base := range []string{"state", "cache"} {
				if err := os.MkdirAll(filepath.Join(home, base, "beam"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			// systemd remembers the original path even after the folders move.
			const ctl = `#!/bin/sh
if [ "$2" = show ]; then
    printf '%s\n' "$XDG_STATE_HOME/beam/schedule/$5"
else
    printf '%s\n' "$*" >>"$HOME/units"
fi
`
			if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "systemctl"), []byte(ctl), 0700); err != nil {
				t.Fatal(err)
			}
			ok := func(args ...string) string {
				t.Helper()
				code, out, errs := run(args...)
				if code != 0 {
					t.Fatalf("%v: exit %d, %q %q", args, code, out, errs)
				}
				return out
			}
			ok("schedule", "add", "daily", "23:00", "--zone", "UTC", "-s", "=sound", "vol", "19")
			store := schedule.UserStore()
			records, err := store.List(t.Context())
			if err != nil || len(records) != 1 {
				t.Fatalf("before move: %v %v", records, err)
			}
			id := records[0].ID
			for _, suffix := range []string{"service", "timer"} {
				unit, err := os.ReadFile(filepath.Join(store.Dir, "rimokon-schedule."+suffix))
				if err != nil || !strings.Contains(string(unit), "Rimokon") {
					t.Errorf("missing Rimokon %s unit: %v", suffix, err)
				}
			}
			if !during {
				ok("settings", "move")
			}
			clock := func() time.Time { return time.Date(2040, 1, 3, 23, 0, 0, 0, time.UTC) }
			calls := 0
			action := func(ctx context.Context, plan schedule.Plan) error {
				calls++
				if during {
					code, out, errs := run("settings", "move")
					if code != 1 || out != "" || !strings.HasSuffix(errs, ": a scheduled command is running, try again in two minutes\n") || strings.Count(errs, "\n") != 1 {
						t.Errorf("move inside the claim: exit %d %q %q", code, out, errs)
					}
					for _, base := range []string{"config", "state", "cache"} {
						if _, err := os.Lstat(filepath.Join(home, base, "rimokon")); !os.IsNotExist(err) {
							t.Errorf("moved %s while a worker was running", base)
						}
					}
				}
				return runSchedulePlan(ctx, plan)
			}
			if err := schedule.UserStore().RunDue(t.Context(), clock, action); err != nil {
				t.Fatal(err)
			}
			if during {
				ok("settings", "move")
			}
			if err := schedule.UserStore().RunDue(t.Context(), clock, action); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || sound.State().Volume != 19 {
				t.Fatalf("calls %d, speaker volume %d", calls, sound.State().Volume)
			}
			if !strings.Contains(ok("settings", "move"), "nothing to move") {
				t.Error("second move was not a no-op")
			}
			if out := ok("schedule", "list", "--json"); !strings.Contains(out, id) || !strings.Contains(out, "succeeded") {
				t.Fatalf("lost schedule or last result: %s", out)
			}
			ok("schedule", "disable", id)
			ok("schedule", "remove", id)
			if out := ok("schedule", "list", "--json"); out != "[]\n" {
				t.Fatalf("removed schedule is still listed: %s", out)
			}
			units, err := os.ReadFile(filepath.Join(home, "units"))
			if err != nil || !strings.Contains(string(units), "stop rimokon-schedule.timer\n--user disable rimokon-schedule.timer") || !strings.Contains(string(units), "disable rimokon-schedule.service") {
				t.Errorf("lost unit ownership after move: %s %v", units, err)
			}
		})
	}
}
