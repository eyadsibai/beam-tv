package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/message"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	dlnasim "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	simlg "github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sleeptimer"
)

// A scheduled message is its text and nothing else, on the TV that's named.
func TestScheduleTakesAMessage(t *testing.T) {
	home := sandbox(t, scheduleConfig+"[tv.box]\nkind = 'cec'\nhost = '/dev/cec0'\n")
	s, _ := config.Settings()
	write := func(line string) {
		if err := os.WriteFile(filepath.Join(home, "config", "beam", "scenes", "bedtime"), []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, line string
		words      []string // after the TV
		want       string   // "" for one that's refused
	}{
		{"one word for all", `message "Bedtime in  10 minutes"`, []string{"message", "Bedtime in  10 minutes"}, "Bedtime in  10 minutes"},
		{"words", "message Bedtime soon", []string{"message", "Bedtime", "soon"}, "Bedtime soon"},
		{"a dash in it", "message Bedtime --over", []string{"message", "Bedtime", "--over"}, "Bedtime --over"},
		{"a dash first", "message -- -10 minutes", []string{"message", "--", "-10", "minutes"}, "-10 minutes"},
		{"over", "message --over SECRET", []string{"message", "--over", "SECRET"}, ""},
		{"for", "message --for 5m SECRET", []string{"message", "--for", "5m", "SECRET"}, ""},
		{"a font", "message --font=/tmp/SECRET.ttf x", []string{"message", "--font=/tmp/SECRET.ttf", "x"}, ""},
		{"stdin", "message --stdin", []string{"message", "--stdin"}, ""},
		{"clear", "message --clear", []string{"message", "--clear"}, ""},
		{"nothing", "message", []string{"message"}, ""},
		{"blank", `message " "`, []string{"message", " "}, ""},
		{"too long", "message " + strings.Repeat("SECRET", 400), []string{"message", strings.Repeat("SECRET", 400)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(tc.line)
			for _, words := range [][]string{append([]string{"-t", "=living"}, tc.words...), {"-t", "=living", "scene", "bedtime"}} {
				plan, err := compileSchedule(s, schedule.Selection{}, words)
				if tc.want == "" {
					if err == nil || strings.Contains(err.Error(), "SECRET") {
						t.Errorf("%q: %+v, %v", words, plan, err)
					}
					continue
				}
				if err != nil || len(plan.Actions) != 1 || plan.Actions[0].Command != "message" || plan.Actions[0].Text != tc.want || plan.Actions[0].Target.Name != "living" {
					t.Errorf("%q: %+v, %v", words, plan, err)
				} else if err := validateSchedule(s, plan); err != nil {
					t.Errorf("%q: %v", words, err)
				}
			}
		})
	}
	for _, target := range []string{"-s =sound", "-t =box", "-t =liv", ""} {
		if _, err := compileSchedule(s, schedule.Selection{}, append(strings.Fields(target), "message", "SECRET")); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%q: %v", target, err)
		}
	}
}

// What it says is in the private schedule file and nowhere else.
func TestScheduleListDoesntSayTheMessage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux timer")
	}
	home, run := sleepHome(t, scheduleConfig)
	code, added, errs := run("schedule", "add", "weekdays", "20:50", "--zone", "UTC", "-t", "=living", "message", "SECRET")
	if code != 0 {
		t.Fatalf("add: %d %q %q", code, added, errs)
	}
	_, plain, _ := run("schedule", "list")
	_, asJSON, _ := run("schedule", "list", "--json")
	var rows []struct{ Actions []map[string]any }
	if err := json.Unmarshal([]byte(asJSON), &rows); err != nil || len(rows) != 1 || len(rows[0].Actions) != 1 || rows[0].Actions[0]["command"] != "message" || len(rows[0].Actions[0]) != 3 {
		t.Errorf("%q, %v", asJSON, err)
	}
	if !strings.Contains(plain, "  tv living message") {
		t.Errorf("%q", plain)
	}
	file := filepath.Join(config.StateDir(), "schedule", "schedules.json")
	if data, err := os.ReadFile(file); err != nil || !strings.Contains(string(data), `"text":"SECRET"`) {
		t.Errorf("%s, %v", data, err)
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", st, err)
	}
	if strings.Contains(added+plain+asJSON, "SECRET") {
		t.Error("the message was shown")
	}
	filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && path != file {
			if data, _ := os.ReadFile(path); strings.Contains(string(data), "SECRET") {
				t.Errorf("the message is in %s", path)
			}
		}
		return nil
	})
}

// scheduleHome is sandbox with a folder for what runs, whose path is short enough for a socket's.
func scheduleHome(t *testing.T, conf string) {
	t.Helper()
	sandbox(t, conf)
	run, err := os.MkdirTemp("", "run")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	t.Setenv("XDG_RUNTIME_DIR", run)
}

// tick has the worker run a schedule for these words, now, and gives its record.
func tick(t *testing.T, words ...string) schedule.Record {
	t.Helper()
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(settings, schedule.Selection{}, words)
	if err != nil {
		t.Fatal(err)
	}
	store := schedule.UserStore()
	rule, _ := schedule.ParseRule("daily", "12:00", "UTC")
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	if _, err := store.Add(t.Context(), rule, plan, at.Add(-time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	var out, errs strings.Builder
	b := &beam{stdout: &out, stderr: &errs, scheduleClock: func() time.Time { return at }}
	b.run(t.Context(), []string{sleeptimer.Hidden, schedule.WorkerVerb})
	rows, err := store.List(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatalf("%+v, %v", rows, err)
	}
	if out.String()+errs.String() != "" {
		t.Errorf("the worker said %q, %q", out.String(), errs.String())
	}
	log, _ := os.ReadFile(filepath.Join(config.StateDir(), "beam.log"))
	if strings.Contains(string(log), "SECRET") {
		t.Errorf("logged: %s", log)
	}
	return rows[0]
}

// A TV that's off stays off, is asked for nothing else, and the schedule says so and goes on.
func TestScheduledMessageToATVThatsOff(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("schedules run on Linux only")
	}
	for _, power := range []string{"Active Standby", "Screen Off", "off"} {
		t.Run(power, func(t *testing.T) {
			sim, err := simlg.Start(simlg.Options{DLNA: true})
			if err != nil {
				t.Fatal(err)
			}
			defer sim.Close()
			scheduleHome(t, "[tv.living]\nkind = 'lg'\nhost = '"+sim.Host()+"'\n")
			if code := (&beam{stdout: io.Discard, stderr: io.Discard}).run(t.Context(), []string{"tv", "vol"}); code != 0 {
				t.Fatalf("pairing: exit %d", code)
			}
			if err := sim.Set(map[string]any{"power": power}); err != nil {
				t.Fatal(err)
			}
			r := tick(t, "-t", "=living", "message", "SECRET")
			if r.LastResult != "TV off" || !r.Enabled {
				t.Errorf("%+v", r)
			}
			if st := sim.State(); st.Power != power || slices.Contains(st.DLNA.Actions, "SetAVTransportURI") {
				t.Errorf("the TV is %q; %v", st.Power, st.DLNA.Actions)
			}
		})
	}
}

// It's shown for 15 s with the default look, over nothing: a film that Rimokon plays there refuses it.
func TestScheduledMessageIsShown(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("schedules run on Linux only")
	}
	if _, err := message.FFmpeg(context.Background()); err != nil {
		t.Skip("a message needs FFmpeg")
	}
	sim, err := dlnasim.Start(dlnasim.Options{})
	if err != nil {
		t.Skip(err)
	}
	defer sim.Close()
	scheduleHome(t, "[cast]\ndlna_port = 0\n[tv.den]\nkind = 'dlna'\nhost = '"+sim.Host()+"'\n")
	start := time.Now()
	r := tick(t, "-t", "=den", "message", "SECRET")
	if st := sim.State(); r.LastResult != "succeeded" || st.State != "STOPPED" || !strings.HasSuffix(st.URI, ".mp4") || time.Since(start) < 14*time.Second {
		t.Errorf("%+v; the TV: %s %s, after %v", r, st.State, st.URI, time.Since(start))
	}
}

// Something Rimokon plays goes on: the caster is asked for the TV without --over, and its no is the end of it.
func TestScheduledMessageLeavesWhatPlaysAlone(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("schedules run on Linux only")
	}
	scheduleHome(t, "[tv.den]\nkind = 'dlna'\nhost = '127.0.0.80'\n")
	dir := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "cast")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan string, 8)
	go func() {
		defer close(asked)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if line, _ := bufio.NewReader(c).ReadString('\n'); line != "" {
				asked <- line
				io.WriteString(c, `{"ok": false, "error": "message: a film is playing"}`+"\n")
			}
			c.Close()
		}
	}()
	r := tick(t, "-t", "=den", "message", "SECRET")
	l.Close()
	var all []string
	for line := range asked {
		all = append(all, line)
	}
	if r.LastResult != "failed" || len(all) != 1 || !strings.Contains(all[0], `"over": false`) || strings.Contains(all[0], "SECRET") {
		t.Errorf("%s; the caster was asked %q", r.LastResult, all)
	}
}
