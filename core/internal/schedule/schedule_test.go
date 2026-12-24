package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

func TestMain(m *testing.M) { os.Setenv("BEAM_NO_DISCOVERY", "1"); os.Exit(m.Run()) }

func instant(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestCivilOccurrences(t *testing.T) {
	cases := []struct{ days, clock, zone, after, next string }{
		{"weekdays", "23:00", "UTC", "2026-03-06T23:01:00Z", "2026-03-09T23:00:00Z"},
		{"daily", "02:30", "America/New_York", "2026-03-07T08:00:00Z", "2026-03-09T06:30:00Z"},
		{"daily", "01:30", "America/New_York", "2026-11-01T00:00:00Z", "2026-11-01T05:30:00Z"},
		{"daily", "01:30", "America/New_York", "2026-11-01T05:31:00Z", "2026-11-02T06:30:00Z"},
		{"weekends", "12:00", "Asia/Riyadh", "2026-03-09T00:00:00Z", "2026-03-14T09:00:00Z"},
	}
	for _, c := range cases {
		r, err := ParseRule(c.days, c.clock, c.zone)
		if err != nil {
			t.Fatal(err)
		}
		if next := r.Next(instant(c.after), ""); !next.Equal(instant(c.next)) {
			t.Errorf("%v after %s: next %s, want %s", r, c.after, next, c.next)
		}
	}
}

func TestGraceAndDuplicateLocalTime(t *testing.T) {
	r, err := ParseRule("daily", "01:30", "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	created := instant("2026-10-30T00:00:00Z")
	for _, c := range []struct{ now, claimed, want string }{
		{"2026-11-01T05:29:59Z", "", ""},
		{"2026-11-01T05:30:00Z", "", "2026-11-01"},
		{"2026-11-01T05:31:00Z", "", "2026-11-01"},
		{"2026-11-01T05:31:01Z", "", ""},
		{"2026-11-01T06:30:00Z", "", ""},
		{"2026-11-01T05:30:01Z", "2026-11-01", ""},
		{"2026-10-31T05:30:00Z", "2026-11-01", ""},
	} {
		if got := r.Due(instant(c.now), created, c.claimed); got != c.want {
			t.Errorf("%s claim %q: got %q want %q", c.now, c.claimed, got, c.want)
		}
	}
	r, _ = ParseRule("daily", "23:59", "UTC")
	if got := r.Due(instant("2026-03-07T00:00:00Z"), instant("2026-03-01T00:00:00Z"), ""); got != "2026-03-06" {
		t.Fatalf("midnight grace got %q", got)
	}
	if got := r.Due(instant("2026-03-06T23:59:30Z"), instant("2026-03-06T23:59:10Z"), ""); got != "" {
		t.Fatal("new schedule ran an occurrence before creation")
	}
}

func TestFutureClaimAfterBadClockDoesNotBlockSchedule(t *testing.T) {
	r, err := ParseRule("daily", "23:00", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	created := instant("2026-03-01T00:00:00Z")
	at := instant("2026-03-05T23:00:00Z")
	for _, claim := range []string{"2030-01-01", "2026-03-07"} {
		if got := r.Due(at, created, claim); got != "2026-03-05" {
			t.Errorf("future claim %s stopped today's occurrence: %q", claim, got)
		}
		if got := r.Next(at.Add(-time.Second), claim); !got.Equal(at) {
			t.Errorf("future claim %s hid the next occurrence: %s", claim, got)
		}
	}
	for _, claim := range []string{"2026-03-05", "2026-03-06"} {
		if got := r.Due(at, created, claim); got != "" {
			t.Errorf("recent claim %s allowed a replay: %q", claim, got)
		}
		day, _ := time.Parse("2006-01-02", claim)
		if got := r.Next(at.Add(-time.Second), claim); !got.Equal(day.AddDate(0, 0, 1).Add(23 * time.Hour)) {
			t.Errorf("recent claim %s did not advance next occurrence: %s", claim, got)
		}
	}
}

func TestRuleRefusesInvalidInputs(t *testing.T) {
	for _, c := range [][3]string{{"monthly", "12:00", "UTC"}, {"daily", "24:00", "UTC"}, {"daily", "1:00", "UTC"}, {"daily", "12:00", "Local"}, {"daily", "12:00", "/etc/localtime"}, {"daily", "12:00", "No/Such_Zone"}} {
		if _, err := ParseRule(c[0], c[1], c[2]); err == nil {
			t.Errorf("accepted %v", c)
		}
	}
}

func examplePlan() Plan {
	return Plan{Actions: []Action{{Target: Target{Type: "tv", Name: "living", Revision: strings.Repeat("a", 64)}, Command: "off"}}}
}

func TestDurableClaimBeforeActionAndNoRetry(t *testing.T) {
	ctx := context.Background()
	s := Store{Dir: t.TempDir()}
	r, _ := ParseRule("daily", "23:00", "UTC")
	created := instant("2026-03-01T22:00:00Z")
	if _, err := s.Add(ctx, r, examplePlan(), created, nil); err != nil {
		t.Fatal(err)
	}
	at := instant("2026-03-01T23:00:01Z")
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.RunDue(ctx, func() time.Time { return at }, func(context.Context, Plan) error {
			if calls.Add(1) != 1 {
				return ErrChanged
			}
			rows, err := s.List(ctx)
			if err != nil || len(rows) != 1 || rows[0].LastClaim != "2026-03-01" || rows[0].LastResult != "claimed" {
				t.Errorf("claim not durable before action: %+v, %v", rows, err)
			}
			close(entered)
			<-release
			return errors.New("ambiguous delivery")
		})
	}()
	<-entered
	if err := s.RunDue(ctx, func() time.Time { return at }, func(context.Context, Plan) error { calls.Add(1); return nil }); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// A new Store models the next worker process, seeing the durable state.
	again := Store{Dir: s.Dir}
	if err := again.RunDue(ctx, func() time.Time { return at.Add(20 * time.Second) }, func(context.Context, Plan) error { calls.Add(1); return nil }); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("occurrence ran %d times", calls.Load())
	}
	rows, _ := again.List(ctx)
	if rows[0].LastResult != "failed" {
		t.Fatalf("result %q", rows[0].LastResult)
	}
}

func TestChangedTargetAndRemoval(t *testing.T) {
	ctx := context.Background()
	s := Store{Dir: t.TempDir()}
	r, _ := ParseRule("daily", "23:00", "UTC")
	created := instant("2026-03-01T22:00:00Z")
	a, err := s.Add(ctx, r, examplePlan(), created, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Add(ctx, r, examplePlan(), created, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Change(ctx, b.ID, true, nil); err != nil {
		t.Fatal(err)
	}
	calls := 0
	if err := s.RunDue(ctx, func() time.Time { return instant("2026-03-01T23:00:00Z") }, func(context.Context, Plan) error { calls++; return ErrChanged }); err != nil {
		t.Fatal(err)
	}
	rows, err := s.List(ctx)
	if err != nil || len(rows) != 1 || rows[0].ID != a.ID || rows[0].Enabled || rows[0].LastResult != "needs review" || calls != 1 {
		t.Fatalf("rows=%+v calls=%d err=%v", rows, calls, err)
	}
	if err := s.RunDue(ctx, func() time.Time { return instant("2026-03-02T23:00:00Z") }, func(context.Context, Plan) error { calls++; return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("changed target ran again")
	}
}

func TestReviewDisablesChangedPlanBeforeItIsDue(t *testing.T) {
	ctx := context.Background()
	s := Store{Dir: t.TempDir()}
	r, _ := ParseRule("daily", "23:00", "UTC")
	if _, err := s.Add(ctx, r, examplePlan(), instant("2026-03-01T22:00:00Z"), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Review(ctx, func(p Plan) (Plan, error) { return p, ErrChanged }); err != nil {
		t.Fatal(err)
	}
	rows, err := s.List(ctx)
	if err != nil || len(rows) != 1 || rows[0].Enabled || rows[0].LastResult != "needs review" || rows[0].LastClaim != "" {
		t.Fatalf("changed plan held before due: %+v, %v", rows, err)
	}
}

func TestClaimSurvivesInterruptedWorker(t *testing.T) {
	ctx := context.Background()
	s := Store{Dir: t.TempDir()}
	r, _ := ParseRule("daily", "23:00", "UTC")
	rec, err := s.Add(ctx, r, examplePlan(), instant("2026-03-01T22:00:00Z"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a process that persisted the claim, then died before recording a result.
	rec.LastClaim, rec.LastResult = "2026-03-01", "claimed"
	if err := s.write([]Record{rec}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	if err := s.RunDue(ctx, func() time.Time { return instant("2026-03-01T23:00:30Z") }, func(context.Context, Plan) error { calls++; return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("interrupted occurrence was replayed")
	}
}

func TestCorruptRecordDoesNotStopOtherSchedulesOrExposeArguments(t *testing.T) {
	for _, tc := range []struct {
		name    string
		corrupt func(*Record)
	}{
		{"unrecognised app", func(r *Record) { r.Plan.Actions[0].Command = "app"; r.Plan.Actions[0].App = "unreviewed argument" }},
		{"unrecognised result", func(r *Record) { r.LastResult = "unreviewed result" }},
		{"invalid MAC digest", func(r *Record) { r.Plan.Actions[0].Target.MACRevision = "invalid digest" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := Store{Dir: t.TempDir()}
			r, _ := ParseRule("daily", "23:00", "UTC")
			created := instant("2026-03-01T22:00:00Z")
			bad, err := s.Add(ctx, r, examplePlan(), created, nil)
			if err != nil {
				t.Fatal(err)
			}
			good, err := s.Add(ctx, r, examplePlan(), created, nil)
			if err != nil {
				t.Fatal(err)
			}
			tc.corrupt(&bad)
			if err := s.write([]Record{bad, good}); err != nil {
				t.Fatal(err)
			}
			rows, err := s.List(ctx)
			if err != nil || len(rows) != 2 {
				t.Fatalf("list: %v %v", rows, err)
			}
			if rows[0].Enabled || rows[0].LastResult != "needs review" || len(rows[0].Plan.Actions) != 0 {
				t.Fatal("invalid plan was exposed or active")
			}
			calls := 0
			if err := s.RunDue(ctx, func() time.Time { return instant("2026-03-01T23:00:00Z") }, func(_ context.Context, p Plan) error {
				calls++
				if p.Actions[0].Command != "off" {
					t.Error("invalid action was run")
				}
				return nil
			}); err != nil || calls != 1 {
				t.Fatalf("valid plan blocked: %v (%d calls)", err, calls)
			}
			if err := s.Change(ctx, bad.ID, true, nil); err != nil {
				t.Fatal(err)
			}
			rows, err = s.List(ctx)
			if err != nil || len(rows) != 1 || rows[0].ID != good.ID || rows[0].LastResult != "succeeded" {
				t.Fatalf("rows: %+v %v", rows, err)
			}
		})
	}
}

// A record with an unrecognised or malformed action must stay disarmed
// even if a later build can read it again. Preserve the raw action for review.
func TestReviewPersistsDisarmedInvalidRecord(t *testing.T) {
	ctx := t.Context()
	s := Store{Dir: t.TempDir()}
	r, _ := ParseRule("daily", "23:00", "UTC")
	bad, err := s.Add(ctx, r, examplePlan(), instant("2026-03-01T22:00:00Z"), nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["plan"] = json.RawMessage(`"malformed but removable"`)
	data, err = json.Marshal(map[string]any{"version": 1, "records": []any{raw}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Dir, "schedules.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Review(ctx, func(p Plan) (Plan, error) { t.Error("invalid plan was reviewed as executable"); return p, nil }); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Records []struct {
			Enabled    bool
			LastResult string `json:"last_result"`
			Plan       json.RawMessage
		}
	}
	if err := json.Unmarshal(data, &saved); err != nil || len(saved.Records) != 1 {
		t.Fatal(err)
	}
	got := saved.Records[0]
	if got.Enabled || got.LastResult != "needs review" || string(got.Plan) != `"malformed but removable"` {
		t.Fatal("unreadable plan was not durably disarmed and preserved")
	}
	if err := s.Change(ctx, bad.ID, true, nil); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.List(ctx); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestFailedOccurrenceLogsOnlyIDAndResult(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	s := UserStore()
	r, _ := ParseRule("daily", "23:00", "UTC")
	at := instant("2026-03-01T23:00:00Z")
	row, err := s.Add(t.Context(), r, examplePlan(), at.Add(-time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.RunDue(t.Context(), func() time.Time { return at }, func(context.Context, Plan) error { return errors.New("untrusted reply with private fixture text") }); err != nil {
			t.Fatal(err)
		}
	}
	log, err := os.ReadFile(rimokonlog.Path())
	if err != nil || strings.Count(string(log), row.ID+" failed") != 1 || strings.Contains(string(log), "private fixture text") || !strings.Contains(string(log), " WARN ") {
		t.Fatalf("failed run warning missing or unsafe: %v", err)
	}
}

func TestWorkersCannotOverlapDifferentSchedules(t *testing.T) {
	ctx := context.Background()
	s := Store{Dir: t.TempDir()}
	r, _ := ParseRule("daily", "23:00", "UTC")
	for range 2 {
		if _, err := s.Add(ctx, r, examplePlan(), instant("2026-03-01T22:00:00Z"), nil); err != nil {
			t.Fatal(err)
		}
	}
	at := instant("2026-03-01T23:00:00Z")
	now := func() time.Time { return at }
	var count atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	run := func(context.Context, Plan) error {
		if count.Add(1) == 1 {
			close(entered)
			<-release
		}
		return nil
	}
	go func() { done <- s.RunDue(ctx, now, run) }()
	<-entered
	err := s.RunDue(ctx, now, run)
	overlapped := count.Load() != 1
	close(release)
	workerErr := <-done
	if err != nil || workerErr != nil || overlapped || count.Load() != 2 {
		t.Fatalf("workers overlapped or omitted work: count=%d overlap=%v errors %v %v", count.Load(), overlapped, err, workerErr)
	}
}

func TestTimerFailureLeavesNoUnsafeSchedule(t *testing.T) {
	ctx := context.Background()
	s := Store{Dir: t.TempDir()}
	r, _ := ParseRule("daily", "23:00", "UTC")
	created := instant("2026-03-01T22:00:00Z")
	fail := func() error { return errors.New("timer refused") }
	if _, err := s.Add(ctx, r, examplePlan(), created, fail); err == nil {
		t.Fatal("add succeeded without timer")
	}
	rows, _ := s.List(ctx)
	if len(rows) != 0 {
		t.Fatal("failed add left schedule")
	}
	rec, err := s.Add(ctx, r, examplePlan(), created, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Change(ctx, rec.ID, false, func(bool) error { return fail() }); err == nil {
		t.Fatal("stop failure was hidden")
	}
	rows, _ = s.List(ctx)
	if len(rows) != 1 || rows[0].Enabled {
		t.Fatal("stop failure left schedule enabled")
	}
}

func TestCompletionDoesNotClearReviewRequestedDuringAction(t *testing.T) {
	ctx := context.Background()
	s := Store{Dir: t.TempDir()}
	r, _ := ParseRule("daily", "23:00", "UTC")
	if _, err := s.Add(ctx, r, examplePlan(), instant("2026-03-01T22:00:00Z"), nil); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.RunDue(ctx, func() time.Time { return instant("2026-03-01T23:00:00Z") }, func(context.Context, Plan) error { close(entered); <-release; return nil })
	}()
	<-entered
	err := s.Review(ctx, func(p Plan) (Plan, error) { return p, ErrChanged })
	close(release)
	workerErr := <-done
	rows, listErr := s.List(ctx)
	if err != nil || workerErr != nil || listErr != nil || len(rows) != 1 || rows[0].Enabled || rows[0].LastResult != "needs review" {
		t.Fatalf("completion hid review: %+v %v %v %v", rows, err, workerErr, listErr)
	}
}

func TestSchedule726MissedQueueOccurrenceIsRecorded(t *testing.T) {
	ctx := t.Context()
	store := Store{Dir: t.TempDir()}
	rule, _ := ParseRule("daily", "23:00", "UTC")
	created := instant("2026-03-01T22:00:00Z")
	for range 2 {
		if _, err := store.Add(ctx, rule, examplePlan(), created, nil); err != nil {
			t.Fatal(err)
		}
	}
	at := instant("2026-03-01T23:00:01Z")
	calls := 0
	if err := store.RunDue(ctx, func() time.Time { return at }, func(context.Context, Plan) error {
		calls++
		at = at.Add(61 * time.Second)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.List(ctx)
	if err != nil || len(rows) != 2 || calls != 1 || rows[1].LastClaim != "2026-03-01" || rows[1].LastResult != "missed" || !rows[1].Enabled {
		t.Fatalf("queue elapsed: %v, calls %d, rows %+v", err, calls, rows)
	}
	// A clock correction cannot replay the consumed missed occurrence.
	at = instant("2026-03-01T23:00:20Z")
	if err := store.RunDue(ctx, func() time.Time { return at }, func(context.Context, Plan) error { calls++; return nil }); err != nil || calls != 1 {
		t.Fatalf("same-date replay: %v, calls %d", err, calls)
	}
	at = instant("2026-03-02T23:00:01Z")
	if err := store.RunDue(ctx, func() time.Time { return at }, func(context.Context, Plan) error { calls++; return nil }); err != nil || calls != 3 {
		t.Fatalf("next-date run: %v, calls %d", err, calls)
	}
}

func TestWorkerNeverRecreatesMovedDirectory(t *testing.T) {
	home := t.TempDir()
	s := Store{Dir: filepath.Join(home, "beam", "schedule")}
	rule, _ := ParseRule("daily", "23:00", "UTC")
	at := instant("2026-03-01T23:00:00Z")
	if _, err := s.Add(t.Context(), rule, examplePlan(), at.Add(-time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	before, after := filepath.Join(home, "beam"), filepath.Join(home, "rimokon")
	if err := os.Rename(before, after); err != nil {
		t.Fatal(err)
	}
	calls := 0
	tick := func(store Store) {
		if err := store.RunDue(t.Context(), func() time.Time { return at }, func(context.Context, Plan) error { calls++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	tick(s)
	if _, err := os.Lstat(before); !os.IsNotExist(err) {
		t.Fatalf("stale worker recreated %s during move", before)
	}
	if err := os.Symlink(after, before); err != nil {
		t.Fatal(err)
	}
	tick(Store{Dir: filepath.Join(after, "schedule")})
	tick(s)
	if calls != 1 {
		t.Fatalf("%d runs after move", calls)
	}
}
