package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	driverlg "github.com/eyadsibai/beam-tv/core/internal/drivers/lg"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/samsung"
	"github.com/eyadsibai/beam-tv/core/internal/schedule"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	simlg "github.com/eyadsibai/beam-tv/core/internal/sim/lg"
	simsamsung "github.com/eyadsibai/beam-tv/core/internal/sim/samsung"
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

func TestScheduleRetainsDeviceIdentityAcrossLearnedChanges(t *testing.T) {
	const original = `[tv.living]
kind='lg'
host='127.0.0.80'
mac='aa:bb:cc:dd:ee:ff'
[speaker.sound]
kind='sonos'
host='127.0.0.82'
[tv.cec]
kind='cec'
host='/dev/cec0'
addr=0
[tv.android]
kind='androidtv'
host='127.0.0.83'
adb=true
adbport=5555
`
	home := sandbox(t, original)
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, command, from, to string
		changed                 bool
	}{
		{"same LG at new address", "-t =living mute", "127.0.0.80", "127.0.0.81", false},
		{"same MAC written differently", "-t =living mute", "aa:bb:cc:dd:ee:ff", "AA-BB-CC-DD-EE-FF", false},
		{"replacement at same host", "-t =living mute", "aa:bb:cc:dd:ee:ff", "aa:bb:cc:dd:ee:01", true},
		{"other kind", "-t =living mute", "kind='lg'", "kind='samsung'", true},
		{"learned ancillary port", "-t =android mute", "adbport=5555", "adbport=5566", false},
		{"unknown MAC uses address", "-t =android mute", "127.0.0.83", "127.0.0.84", true},
		{"known MAC becomes absent at same address", "-t =living mute", "mac='aa:bb:cc:dd:ee:ff'", "", false},
		{"speaker address changed", "-s =sound mute", "127.0.0.82", "127.0.0.85", true},
		{"CEC adapter changed", "-t =cec off", "/dev/cec0", "/dev/cec1", true},
		{"CEC logical target changed", "-t =cec off", "addr=0", "addr=1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := compileSchedule(settings, schedule.Selection{}, strings.Fields(tc.command))
			if err != nil {
				t.Fatal(err)
			}
			rewrite(t, home, strings.Replace(original, tc.from, tc.to, 1))
			fresh, err := config.Settings()
			if err != nil {
				t.Fatal(err)
			}
			if err := validateSchedule(fresh, plan); (err != nil) != tc.changed {
				t.Fatalf("validate = %v, changed = %t", err, tc.changed)
			}
		})
	}
	path := filepath.Join(home, "config", "beam", "scenes", "quiet")
	if err := os.WriteFile(path, []byte("-t =living mute\n-s =sound vol 20\n"), 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(settings, schedule.Selection{}, strings.Fields("scene quiet"))
	if err != nil {
		t.Fatal(err)
	}
	rewrite(t, home, strings.Replace(original, "127.0.0.80", "127.0.0.81", 1))
	fresh, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateSchedule(fresh, plan); err != nil {
		t.Fatal("scene's learned address change:", err)
	}
	encoded, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "127.0.0.") || strings.Contains(string(encoded), "aa:bb:cc") {
		t.Fatal("stored schedule exposed receiver identity")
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

func TestScheduleWorkerReviewsRunsAndStopsIdleTimer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux worker")
	}
	home, run := sleepHome(t, scheduleConfig)
	bin := os.Getenv("PATH")
	logPath := filepath.Join(home, "systemctl.log")
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nif [ \"$2\" = show ]; then printf '%s\\n' \"$XDG_STATE_HOME/beam/schedule/beam-schedule.timer\"; else printf '%s\\n' \"$@\" >> \"$HOME/systemctl.log\"; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	sound, err := simsonos.Start(simsonos.Options{Host: "127.0.0.82"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sound.Close() })
	// Install the fake owned timer through the public command.
	if code, _, stderr := run("schedule", "add", "daily", "22:00", "--zone", "UTC", "-t", "=living", "mute"); code != 0 {
		t.Fatal(stderr)
	}
	store := schedule.UserStore()
	rows, err := store.List(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	changedID := rows[0].ID
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(settings, schedule.Selection{}, strings.Fields("-s =sound vol 19"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2030, 1, 2, 23, 0, 0, 0, time.UTC)
	rule, _ := schedule.ParseRule("daily", "23:00", "UTC")
	good, err := store.Add(t.Context(), rule, plan, at.Add(-time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	rewrite(t, home, strings.Replace(scheduleConfig, "127.0.0.80", "127.0.0.83", 1))
	worker := func() {
		var out, errs bytes.Buffer
		b := &beam{executable: filepath.Join(bin, "beam"), stdout: &out, stderr: &errs, scheduleClock: func() time.Time { return at }}
		if code := b.run(t.Context(), []string{"--sleep-timer", "schedule-worker"}); code != 0 {
			t.Fatalf("worker %d: %s", code, errs.String())
		}
	}
	if code, _, _ := run("schedule", "--worker"); code != 2 {
		t.Fatal("old public worker invocation should be refused")
	}
	if code, _, _ := run("--sleep-timer", "schedule-worker", "extra"); code != 2 {
		t.Fatal("private worker invocation accepted extra arguments")
	}
	worker()
	rows, err = store.List(t.Context())
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if rows[0].ID != changedID || rows[0].Enabled || rows[0].LastResult != "needs review" || rows[1].ID != good.ID || rows[1].LastResult != "succeeded" || sound.State().Volume != 19 {
		t.Fatalf("worker skipped review or run: %+v", rows)
	}
	log, dataErr := os.ReadFile(beamlog.Path())
	if dataErr != nil || !strings.Contains(string(log), changedID+" needs review") || strings.Contains(string(log), "127.0.0.") {
		t.Fatalf("missing or unsafe review warning: %v", dataErr)
	}
	if err := store.Change(t.Context(), good.ID, true, nil); err != nil {
		t.Fatal(err)
	}
	worker()
	calls, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(calls), "disable\n--now\nbeam-schedule.timer") {
		t.Fatal("worker didn't stop the idle timer")
	}
	// The same review must be logged only once, even on a subsequent tick.
	log, err = os.ReadFile(beamlog.Path())
	if err != nil || strings.Count(string(log), changedID+" needs review") != 1 {
		t.Fatal("review warning repeated")
	}
}

func TestSchedulePlanWillNotRunAnotherActionAfterWallClockJump(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("simulator fixture")
	}
	home := sandbox(t, scheduleConfig)
	sound, err := simsonos.Start(simsonos.Options{Host: "127.0.0.82"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sound.Close() })
	if err := os.WriteFile(filepath.Join(home, "config", "beam", "scenes", "quiet"), []byte("-s =sound vol 19\n-s =sound mute\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(s, schedule.Selection{}, strings.Fields("scene quiet"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2030, 1, 2, 23, 0, 0, 0, time.UTC)
	now := func() time.Time {
		if sound.State().Volume == 19 {
			return at.Add(time.Hour)
		}
		return at
	}
	if err := runSchedulePlanWithClock(t.Context(), plan, now); err == nil || sound.State().Volume != 19 || sound.State().Muted {
		t.Fatal("scene continued after its wall-clock deadline")
	}
}

// An already-off Samsung must complete the off action without a remote connection,
// so the rest of the scheduled scene can run. An on TV still requires saved pairing.
func TestScheduleSamsungOffChecksStandbyBeforePairing(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("multi-address simulator fixture")
	}
	conf := strings.Replace(scheduleConfig, "kind = 'lg'", "kind = 'samsung'", 1)
	home := sandbox(t, conf)
	tv, err := simsamsung.Start(simsamsung.Options{Host: "127.0.0.80"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tv.Close() })
	sound, err := simsonos.Start(simsonos.Options{Host: "127.0.0.82"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sound.Close() })
	driver := samsung.New(device.Config{Kind: "samsung", Name: "living", Host: tv.Host()}).(*samsung.Driver)
	if _, err := driver.Pair(t.Context(), io.Discard); err != nil {
		t.Fatal(err)
	}
	before := tv.State()
	scene := filepath.Join(home, "config", "beam", "scenes", "quiet")
	if err := os.WriteFile(scene, []byte("tv off\n-s =sound vol 17\n"), 0600); err != nil {
		t.Fatal(err)
	}
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(settings, schedule.Selection{}, strings.Fields("-t =living scene quiet"))
	if err != nil {
		t.Fatal(err)
	}
	if err := tv.Set(map[string]any{"power": "standby"}); err != nil {
		t.Fatal(err)
	}
	if err := runSchedulePlan(t.Context(), plan); err != nil {
		t.Fatalf("already-off Samsung interrupted the scene: %v", err)
	}
	if state := tv.State(); state.Power != "standby" || len(state.Keys) != len(before.Keys) || state.Prompts != before.Prompts || sound.State().Volume != 17 {
		t.Fatal("standby off did not preserve power and pairing while completing the scene")
	}
	if err := tv.Set(map[string]any{"power": "on"}); err != nil {
		t.Fatal(err)
	}
	if err := runSchedulePlan(t.Context(), plan); err != nil {
		t.Fatalf("paired Samsung off failed: %v", err)
	}
	limit := time.Now().Add(2 * time.Second)
	for tv.State().Power != "standby" && time.Now().Before(limit) {
		time.Sleep(10 * time.Millisecond)
	}
	if state := tv.State(); state.Power != "standby" || len(state.Keys) != len(before.Keys)+1 || state.Prompts != before.Prompts {
		t.Fatal("paired off did not send exactly one power key")
	}
	if err := tv.Set(map[string]any{"power": "on"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(config.KeysDir(), "living.samsung-token")); err != nil {
		t.Fatal(err)
	}
	if err := runSchedulePlan(t.Context(), plan); err == nil {
		t.Fatal("scheduled off paired with an unpaired on TV")
	}
	if state := tv.State(); state.Power != "on" || len(state.Keys) != len(before.Keys)+1 || state.Prompts != before.Prompts {
		t.Fatal("scheduled off sent an unpaired key or prompted")
	}
}

type scheduleReadinessDriver struct {
	device.Driver
	kind                         string
	replies                      []error
	connections, queries, closes int
	modes                        []device.PairMode
}
type scheduleReadinessSession struct {
	device.Session
	driver *scheduleReadinessDriver
}

func (d *scheduleReadinessDriver) Info() device.Info {
	return device.Info{Kind: d.kind}
}
func (d *scheduleReadinessDriver) Connect(_ context.Context, mode device.PairMode) (device.Session, error) {
	d.connections++
	d.modes = append(d.modes, mode)
	return &scheduleReadinessSession{driver: d}, nil
}
func (s *scheduleReadinessSession) Status(context.Context) (device.Status, error) {
	d := s.driver
	i := min(d.queries, len(d.replies)-1)
	d.queries++
	return device.Status{}, d.replies[i]
}
func (s *scheduleReadinessSession) Close() error {
	s.driver.closes++
	return nil
}

// Some drivers open lazy sessions. Readiness depends on a reply from the
// selected receiver, not on constructing the session.
func TestScheduleWaitTVRequiresAStatusReply(t *testing.T) {
	sandbox(t, "")
	for _, tc := range []struct {
		name, kind           string
		replies              []error
		timeout              time.Duration
		wantErr              bool
		queries, connections int
	}{
		{"late receiver", "dlna", []error{device.Errorf(device.ErrNoAnswer, "not ready"), nil}, 4 * time.Second, false, 2, 2},
		{"silent receiver", "dlna", []error{device.Errorf(device.ErrNoAnswer, "not ready")}, 100 * time.Millisecond, true, 1, 1},
		{"standby receiver", "cec", []error{device.Errorf(device.ErrOff, "off")}, 100 * time.Millisecond, true, 1, 1},
		{"eager connection", "lg", []error{nil}, 4 * time.Second, false, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &scheduleReadinessDriver{kind: tc.kind, replies: tc.replies}
			err := waitScheduledTV(t.Context(), d, tc.timeout)
			if tc.wantErr && !errors.Is(err, context.DeadlineExceeded) || !tc.wantErr && err != nil {
				t.Fatalf("wait error %v", err)
			}
			if d.queries != tc.queries || d.connections != tc.connections || d.closes != tc.connections {
				t.Fatalf("queries=%d connections=%d closes=%d, want %d queries and %d sessions", d.queries, d.connections, d.closes, tc.queries, tc.connections)
			}
			for _, mode := range d.modes {
				if mode != device.PairNever {
					t.Fatal("scheduled wait may pair")
				}
			}
		})
	}
}

func TestScheduledOffLeavesAnotherSleepTimerAlone(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux timer")
	}
	for _, tc := range []struct {
		name, sleepingHost string
		otherProfile       bool
	}{
		{"same name different TV", "127.0.0.81", false},
		{"same TV different profile", "127.0.0.80", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, run := sleepHome(t, scheduleConfig)
			sleepConfig := strings.Replace(scheduleConfig, "127.0.0.80", tc.sleepingHost, 1)
			if tc.otherProfile {
				dir := filepath.Join(home, "other-config", "beam")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(sleepConfig), 0600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("XDG_CONFIG_HOME", filepath.Dir(dir))
			} else {
				rewrite(t, home, sleepConfig)
			}
			if code, _, errs := run("-t", "living", "off", "--in", "5m"); code != 0 {
				t.Fatal(errs)
			}
			tok := token(t, home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
			rewrite(t, home, scheduleConfig)
			tv, err := simlg.Start(simlg.Options{Host: "127.0.0.80"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { tv.Close() })
			drv := driverlg.New(device.Config{Kind: "lg", Name: "living", Host: "127.0.0.80"})
			sess, err := drv.Connect(t.Context(), device.PairIfNeeded)
			if err != nil {
				t.Fatal(err)
			}
			sess.Close()
			s, err := config.Settings()
			if err != nil {
				t.Fatal(err)
			}
			plan, err := compileSchedule(s, schedule.Selection{}, strings.Fields("-t =living off"))
			if err != nil {
				t.Fatal(err)
			}
			if err := runSchedulePlan(t.Context(), plan); err != nil {
				t.Fatal(err)
			}
			if tv.State().Power == "Active" {
				t.Fatal("scheduled off did not turn its own TV off")
			}
			if _, ok := sleeptimer.Current("living", tok); !ok {
				t.Fatal("scheduled off cancelled another TV or profile's timer")
			}
		})
	}
}

func TestScheduledOffRecordsCleanupFailureSeparately(t *testing.T) {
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
	sess, err := drv.Connect(t.Context(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()
	if code, _, errs := run("-t", "living", "off", "--in", "5m"); code != 0 {
		t.Fatal(errs)
	}
	// The timer record is inaccessible: old Cancel silently treated a read
	// failure as no timer. The delivery itself can still succeed.
	path := filepath.Join(home, "run", "beam-sleep", "living.json")
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(settings, schedule.Selection{}, strings.Fields("-t =living off"))
	if err != nil {
		t.Fatal(err)
	}
	store := schedule.UserStore()
	rule, _ := schedule.ParseRule("daily", "23:00", "UTC")
	at := time.Date(2030, 1, 2, 23, 0, 0, 0, time.UTC)
	row, err := store.Add(t.Context(), rule, plan, at.Add(-time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RunDue(t.Context(), func() time.Time { return at }, runSchedulePlan); err != nil {
		t.Fatal(err)
	}
	rows, err := store.List(t.Context())
	const partial = "off delivered; sleep timer cleanup failed"
	if err != nil || len(rows) != 1 || rows[0].LastResult != partial || !rows[0].Enabled || tv.State().Power == "Active" {
		t.Fatalf("off delivery and cleanup need distinct outcomes: %+v %v", rows, err)
	}
	log, err := os.ReadFile(beamlog.Path())
	if err != nil || !strings.Contains(string(log), row.ID+" "+partial) {
		t.Fatal("partial outcome was not logged")
	}
	if err := tv.Set(map[string]any{"power": "Active"}); err != nil {
		t.Fatal(err)
	}
	if err := store.RunDue(t.Context(), func() time.Time { return at.Add(30 * time.Second) }, runSchedulePlan); err != nil {
		t.Fatal(err)
	}
	if tv.State().Power != "Active" {
		t.Fatal("uncertain cleanup caused off to be replayed")
	}
}
