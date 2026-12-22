package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	driverlg "github.com/eyadsibai/beam-tv/core/internal/drivers/lg"
	"github.com/eyadsibai/beam-tv/core/internal/schedule"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	simlg "github.com/eyadsibai/beam-tv/core/internal/sim/lg"
	simsonos "github.com/eyadsibai/beam-tv/core/internal/sim/sonos"
	"github.com/eyadsibai/beam-tv/core/internal/sleeptimer"
)

const scheduleConfig = `default = 'living'
[tv.living]
kind = 'lg'
host = '127.0.0.80'
[tv.other]
kind = 'lg'
host = '127.0.0.81'
[speaker.sound]
kind = 'sonos'
host = '127.0.0.82'
`

func TestSchedulePinsExactTargetAndNestedScene(t *testing.T) {
	home := sandbox(t, scheduleConfig)
	writeScene := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, "config", "beam", "scenes", name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeScene("morning", "tv on\nchild\n-s =sound mute\n")
	writeScene("child", "tv vol 28\ntv app plex\n")
	s, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(s, schedule.Selection{}, strings.Fields("-t =living scene morning"))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Actions) != 4 || plan.Actions[0].Target.Name != "living" || plan.Actions[1].Level != 28 || plan.Actions[2].App != "Plex" || plan.Actions[3].Target.Type != "speaker" || plan.Actions[3].Target.Name != "sound" || len(plan.Revisions) != 2 {
		t.Fatalf("wrong plan: %+v", plan)
	}
	// A changed default and process host override cannot change an exact plan.
	rewrite(t, home, strings.Replace(scheduleConfig, "default = 'living'", "default = 'other'", 1))
	t.Setenv("LGTV_HOST", "127.0.0.99")
	s, _ = config.Settings()
	if err := validateSchedule(s, plan); err != nil {
		t.Fatal(err)
	}
	writeScene("child", "tv vol 29\ntv app plex\n")
	if err := validateSchedule(s, plan); !errors.Is(err, schedule.ErrChanged) {
		t.Fatalf("edited nested scene: %v", err)
	}
	writeScene("child", "tv vol 28\ntv app plex\n")
	rewrite(t, home, strings.Replace(scheduleConfig, "127.0.0.80", "127.0.0.83", 1))
	s, _ = config.Settings()
	if err := validateSchedule(s, plan); !errors.Is(err, schedule.ErrChanged) {
		t.Fatalf("changed address: %v", err)
	}
	rewrite(t, home, strings.Replace(scheduleConfig, "[speaker.sound]\nkind = 'sonos'\nhost = '127.0.0.82'\n", "", 1))
	s, _ = config.Settings()
	if err := validateSchedule(s, plan); !errors.Is(err, schedule.ErrChanged) {
		t.Fatalf("forgotten speaker: %v", err)
	}
}

func TestScheduleRefusesUnreviewedCommands(t *testing.T) {
	home := sandbox(t, scheduleConfig)
	s, _ := config.Settings()
	for _, text := range []string{"off", "-t =liv off", "-t =127.0.0.80 off", "-t =living off --in 5m", "-t =living vol 101", "-s =sound on", "-t =living type SECRET", "-t =living app https://example.invalid/token", "-t =living app plex --params SECRET", "-t =living scene ../x"} {
		if _, err := compileSchedule(s, schedule.Selection{}, strings.Fields(text)); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("unsafe scheduling accepted or exposed: %q error %v", text, err)
		}
	}
	path := filepath.Join(home, "config", "beam", "scenes", "unsafe")
	if err := os.WriteFile(path, []byte("off\ntype SECRET\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := compileSchedule(s, schedule.Selection{}, strings.Fields("-t =living scene unsafe")); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("unsafe scene error %v", err)
	}
}

func TestScheduleCLIAddListDisableAndRemove(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux timer")
	}
	_, run := sleepHome(t, scheduleConfig)
	code, out, errs := run("schedule", "add", "weekdays", "23:00", "--zone", "UTC", "-t", "=living", "off")
	if code != 0 {
		t.Fatalf("add: %d %q %q", code, out, errs)
	}
	code, out, errs = run("schedule", "list", "--json")
	if code != 0 {
		t.Fatalf("list: %d %q %q", code, out, errs)
	}
	var entries []struct {
		ID, Zone, State string
		Targets         []struct{ Type, Name string }
		Next            string
	}
	if err := json.Unmarshal([]byte(out), &entries); err != nil || len(entries) != 1 || entries[0].Zone != "UTC" || entries[0].State != "enabled" || entries[0].Targets[0].Name != "living" || entries[0].Next == "" {
		t.Fatalf("list: %q %v", out, err)
	}
	id := entries[0].ID
	if code, _, errs := run("schedule", "disable", id); code != 0 {
		t.Fatal(errs)
	}
	code, out, errs = run("schedule", "list", "--json")
	if code != 0 || !strings.Contains(out, `"state":"disabled"`) {
		t.Fatalf("disabled list: %d %q %q", code, out, errs)
	}
	if code, _, errs := run("schedule", "remove", id); code != 0 {
		t.Fatal(errs)
	}
	if code, out, errs := run("schedule", "list", "--json"); code != 0 || out != "[]\n" {
		t.Fatalf("removed list: %d %q %q", code, out, errs)
	}
	if code, _, _ := run("schedule", "add", "daily", "23:00", "--zone", "UTC", "-t", "=liv", "off"); code != 2 {
		t.Fatal("prefix accepted")
	}
}

func TestScheduleWorkerDoesNotReadRealConfig(t *testing.T) {
	// A legacy/malformed config must not become a reason to fall through to
	// direct selection. A changed or unreadable revision sends no command.
	home := sandbox(t, scheduleConfig)
	s, _ := config.Settings()
	plan, err := compileSchedule(s, schedule.Selection{}, strings.Fields("-t =living off"))
	if err != nil {
		t.Fatal(err)
	}
	rewrite(t, home, "[tv.living\n")
	if err := runSchedulePlan(context.Background(), plan); err == nil {
		t.Fatal("unreadable settings accepted")
	}
}

func TestScheduleListFlagsChangedBeforeDue(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux timer")
	}
	home, run := sleepHome(t, scheduleConfig)
	if code, _, errs := run("schedule", "add", "daily", "23:00", "--zone", "UTC", "-t", "=living", "mute"); code != 0 {
		t.Fatal(errs)
	}
	rewrite(t, home, strings.Replace(scheduleConfig, "127.0.0.80", "127.0.0.83", 1))
	if code, out, errs := run("schedule", "list", "--json"); code != 0 || !strings.Contains(out, `"state":"needs review"`) || strings.Contains(out, `"next"`) {
		t.Fatalf("changed list: %d %s %s", code, out, errs)
	}
}

func TestScheduleSceneEffectsStayOnExactTVAndSpeaker(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("multi-address simulator fixture")
	}
	home := sandbox(t, scheduleConfig)
	living, err := simlg.Start(simlg.Options{Host: "127.0.0.80"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { living.Close() })
	other, err := simlg.Start(simlg.Options{Host: "127.0.0.81"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	sound, err := simsonos.Start(simsonos.Options{Host: "127.0.0.82"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sound.Close() })
	// Pair living explicitly in the isolated simulator before creating a plan.
	drv := driverlg.New(device.Config{Kind: "lg", Name: "living", Host: "127.0.0.80"})
	sess, err := drv.Connect(context.Background(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()
	path := filepath.Join(home, "config", "beam", "scenes", "quiet")
	if err := os.WriteFile(path, []byte("tv mute\n-s =sound vol 17\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(s, schedule.Selection{}, strings.Fields("-t =living scene quiet"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEAM_TV", "other")
	t.Setenv("LGTV_HOST", "127.0.0.81")
	t.Setenv("BEAM_SPEAKER", "sound")
	t.Setenv("BEAM_SONOS_PORT", "1")
	ctx := context.Background()
	store := schedule.Store{Dir: t.TempDir()}
	rule, _ := schedule.ParseRule("daily", "23:00", "UTC")
	at := time.Date(2026, time.March, 1, 23, 0, 0, 0, time.UTC)
	if _, err := store.Add(ctx, rule, plan, at.Add(-time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	if err := store.RunDue(ctx, func() time.Time { return at }, runSchedulePlan); err != nil {
		t.Fatal(err)
	}
	rows, err := store.List(ctx)
	if err != nil || len(rows) != 1 || rows[0].LastResult != "succeeded" {
		t.Fatalf("scheduled run result: %+v %v", rows, err)
	}
	before := len(sound.State().Actions)
	if err := store.RunDue(ctx, func() time.Time { return at.Add(30 * time.Second) }, runSchedulePlan); err != nil {
		t.Fatal(err)
	}
	if len(sound.State().Actions) != before {
		t.Fatal("duplicate occurrence reached the simulator")
	}
	if !living.State().Muted || other.State().Muted || sound.State().Volume != 17 {
		t.Fatalf("wrong effects: living muted %v, other muted %v, speaker volume %d", living.State().Muted, other.State().Muted, sound.State().Volume)
	}
	if err := os.WriteFile(path, []byte("tv unmute\n-s =sound vol 30\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSchedulePlan(context.Background(), plan); !errors.Is(err, schedule.ErrChanged) {
		t.Fatalf("edited scene ran: %v", err)
	}
	if !living.State().Muted || other.State().Muted || sound.State().Volume != 17 {
		t.Fatal("changed scene had device effects")
	}
}

func TestScheduleOffCancelsSleepTimer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux timer")
	}
	home, run := sleepHome(t, scheduleConfig)
	tv, err := simlg.Start(simlg.Options{Host: "127.0.0.80"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tv.Close() })
	drv := driverlg.New(device.Config{Kind: "lg", Name: "living", Host: "127.0.0.80"})
	sess, err := drv.Connect(context.Background(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()
	if code, _, errs := run("-t", "living", "off", "--in", "5m"); code != 0 {
		t.Fatal(errs)
	}
	tok := token(t, home)
	if _, ok := sleeptimer.Current("living", tok); !ok {
		t.Fatal("fixture sleep timer is absent")
	}
	s, _ := config.Settings()
	plan, err := compileSchedule(s, schedule.Selection{}, strings.Fields("-t =living off"))
	if err != nil {
		t.Fatal(err)
	}
	if err := runSchedulePlan(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if tv.State().Power == "Active" {
		t.Fatal("scheduled off did not turn the TV off")
	}
	if _, ok := sleeptimer.Current("living", tok); ok {
		t.Fatal("scheduled off left the previous sleep timer armed")
	}
}

func TestScheduleJSONIncludesZeroVolume(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux scheduler")
	}
	_, run := sleepHome(t, scheduleConfig)
	if code, _, errs := run("schedule", "add", "daily", "23:00", "--zone", "UTC", "-t", "=living", "vol", "0"); code != 0 {
		t.Fatal(errs)
	}
	if code, out, errs := run("schedule", "list", "--json"); code != 0 || !strings.Contains(out, `"level":0`) {
		t.Fatalf("zero level missing: %d %s %s", code, out, errs)
	}
}
