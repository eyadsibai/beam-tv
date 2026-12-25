package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// scheduledAt adds a schedule without a timer to run it.
func scheduledAt(t *testing.T, days, clock, line string) schedule.Record {
	t.Helper()
	s, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(s, schedule.Selection{}, strings.Fields(line))
	if err != nil {
		t.Fatal(err)
	}
	rule, err := schedule.ParseRule(days, clock, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	r, err := schedule.UserStore().Add(t.Context(), rule, plan, time.Now().Add(-time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type nextIn struct {
	ID, At, Command, App, Scene string
	Level                       *int
}

type statusNext struct {
	TV      struct{ Schedule *nextIn }
	Speaker struct{ Schedule *nextIn }
	TVs     []struct {
		ID       string
		Schedule *nextIn
	}
}

func TestStatusSaysWhatsNext(t *testing.T) {
	conf := strings.Replace(scheduleConfig, "host = '127.0.0.80'\n", "host = '127.0.0.80'\nspeaker = 'sound'\n", 1)
	home, run := sleepHome(t, conf)
	status := func() (s statusNext, said string) {
		t.Helper()
		code, out, errs := run("status", "--json")
		if code != 0 || json.Unmarshal([]byte(out), &s) != nil {
			t.Fatalf("status: %d %q %q", code, out, errs)
		}
		return s, out
	}
	if s, out := status(); s.TV.Schedule != nil || strings.Contains(out, `"schedule"`) {
		t.Errorf("with no schedules: %s", out)
	}
	now := time.Now().UTC()
	later, soon := scheduledAt(t, "daily", now.Add(5*time.Hour).Format("15:04"), "-t =living off"), scheduledAt(t, "daily", now.Add(2*time.Hour).Format("15:04"), "-t =living vol 20")
	speaker := scheduledAt(t, "daily", now.Add(3*time.Hour).Format("15:04"), "-s =sound mute")
	s, _ := status()
	at, err := time.Parse(time.RFC3339, s.TV.Schedule.At)
	if got := *s.TV.Schedule; got.ID != soon.ID || got.Command != "vol" || got.Level == nil || *got.Level != 20 || err != nil || at.Before(now) || at.After(now.Add(2*time.Hour)) {
		t.Errorf("next is %+v, %v", got, err)
	}
	for _, tv := range s.TVs {
		if (tv.Schedule != nil) != (tv.ID == "living") {
			t.Errorf("%s: %+v", tv.ID, tv.Schedule)
		}
	}
	if s.Speaker.Schedule == nil || s.Speaker.Schedule.ID != speaker.ID || s.Speaker.Schedule.Command != "mute" {
		t.Errorf("the speaker's is %+v", s.Speaker.Schedule)
	}
	// One that's off, or needs review, isn't coming
	if err := schedule.UserStore().Change(t.Context(), soon.ID, false, nil); err != nil {
		t.Fatal(err)
	}
	if s, _ := status(); s.TV.Schedule == nil || s.TV.Schedule.ID != later.ID || s.TV.Schedule.Command != "off" || s.TV.Schedule.Level != nil {
		t.Errorf("with the first off, next is %+v", s.TV.Schedule)
	}
	rewrite(t, home, strings.Replace(conf, "127.0.0.80", "127.0.0.83", 1))
	if s, _ := status(); s.TV.Schedule != nil {
		t.Errorf("another TV has the name, and next is %+v", s.TV.Schedule)
	}
}

// A scheduled message's text is private: status, which the bar and the web page show, says only that there's one.
func TestStatusKeepsAScheduledMessageToItself(t *testing.T) {
	_, run := sleepHome(t, scheduleConfig)
	scheduledAt(t, "daily", time.Now().UTC().Add(2*time.Hour).Format("15:04"), "-t =living message Bedtime")
	for _, args := range [][]string{{"status"}, {"status", "--json"}} {
		if _, out, errs := run(args...); !strings.Contains(out, "message") || strings.Contains(out+errs, "Bedtime") {
			t.Errorf("%q: %q, %q", args, out, errs)
		}
	}
}

func TestStatusSaysTheNextScene(t *testing.T) {
	home, run := sleepHome(t, scheduleConfig)
	scenes := filepath.Join(home, "config", "beam", "scenes")
	if err := os.MkdirAll(scenes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scenes, "movie"), []byte("on\nvol 20\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scheduledAt(t, "daily", time.Now().UTC().Add(2*time.Hour).Format("15:04"), "-t =living scene movie")
	_, out, _ := run("status", "--json")
	var s statusNext
	if err := json.Unmarshal([]byte(out), &s); err != nil || s.TV.Schedule == nil || s.TV.Schedule.Scene != "movie" || s.TV.Schedule.Command != "" {
		t.Errorf("%v: %+v", err, s.TV.Schedule)
	}
	if _, out, _ := run("status"); !strings.Contains(out, "next:    scene movie, ") {
		t.Errorf("status says %q", out)
	}
}

func TestWhenNext(t *testing.T) {
	zone := time.FixedZone("here", 3600)
	now := time.Date(2026, 12, 25, 22, 30, 0, 0, zone) // a Friday
	for want, at := range map[string]time.Time{
		"23:00":          now.Add(30 * time.Minute),
		"tomorrow 08:00": time.Date(2026, 12, 26, 7, 0, 0, 0, time.UTC),
		"Monday 23:00":   time.Date(2026, 12, 28, 23, 0, 0, 0, zone),
	} {
		if got := whenNext(at, now); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
