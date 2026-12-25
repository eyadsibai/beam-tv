package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestActivityRecovery(t *testing.T) {
	for _, phase := range []string{"intent", "in-flight", "confirmed", "restoring", "unknown", "restored"} {
		t.Run(phase, func(t *testing.T) {
			sandbox(t, "")
			s := activityStore("room")
			j := activityLog{ID: "private", TV: "room", Generation: "one", Steps: []activityStep{{Field: "app", Before: "live", Wanted: "player", Applied: "player", Outcome: phase}}}
			if err := s.save(&j); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(s.path)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal(err, info)
			}
			got, err := s.load()
			if err != nil || got.ID != j.ID {
				t.Fatal(err)
			}
			if active := got.Steps[0].owned(); active != (phase == "confirmed") {
				t.Fatalf("after crash at %s: owned=%v", phase, active)
			}
			if err := os.WriteFile(s.path, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.load(); err == nil {
				t.Fatal("accepted damaged records")
			}
		})
	}
}

func TestActivityCompareAtCommit(t *testing.T) {
	for _, kind := range []string{"hardware", "no condition", "lost reply", "user", "config", "power", "muted", "policy", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			sandbox(t, "")
			s := activityStore("den")
			field := "app"
			if kind == "power" {
				field = "power"
			}
			step := activityStep{Field: field, Before: "old", Applied: "new", Wanted: "new", Outcome: "confirmed"}
			j := activityLog{TV: "den", Generation: "initial", ID: "id", Steps: []activityStep{step}}
			current := "new"
			sent := 0
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			io := activityIO{
				read: func(context.Context, string) (string, error) {
					if kind == "muted" {
						return "", errors.New("unreadable")
					}
					return current, nil
				},
				write: func(context.Context, string, string) error { sent++; current = "changed"; return nil },
				generation: func() string {
					if kind == "config" {
						return "new"
					}
					return "initial"
				},
				check: func(string, string) error {
					if kind == "policy" {
						return errors.New("new cap")
					}
					return nil
				},
			}
			if kind != "no condition" {
				io.compare = func(ctx context.Context, field, observed, before string) (bool, error) {
					if kind == "hardware" {
						current = "handheld"
					}
					if current != observed {
						return false, nil
					}
					sent++
					if kind == "lost reply" {
						return false, errors.New("lost reply")
					}
					current = before
					return true, nil
				}
			}
			if kind == "user" {
				current = "handheld"
			}
			if kind == "cancel" {
				cancel()
			}
			_ = s.undo(ctx, &j, io, false)
			_ = s.undo(ctx, &j, io, false)
			want := 0
			if kind == "lost reply" {
				want = 1
			}
			if sent != want {
				t.Fatalf("unsafe writes: %d", sent)
			}
			if kind == "hardware" && current != "handheld" {
				t.Fatal("handheld lost")
			}
			if kind == "lost reply" && j.Steps[0].owned() {
				t.Fatal("replayed uncertain action")
			}
		})
	}
}

func TestActivityFailedStartReturnsConfirmedOnly(t *testing.T) {
	sandbox(t, "")
	s := activityStore("den")
	j := activityLog{ID: "x", TV: "den", Generation: "ok", Steps: []activityStep{{Field: "volume", Wanted: "17"}, {Field: "app", Wanted: "movie"}}}
	vals := map[string]string{"volume": "10", "app": "home"}
	ops := []string{}
	io := activityIO{
		generation: func() string { return "ok" },
		check:      func(string, string) error { return nil },
		read:       func(_ context.Context, k string) (string, error) { return vals[k], nil },
		write: func(_ context.Context, k, v string) error {
			running, err := s.load()
			if err != nil || !running.pending() {
				t.Fatalf("missing durable intent before %s: %v", k, err)
			}
			ops = append(ops, k)
			if k == "app" {
				return errors.New("refused")
			}
			vals[k] = v
			return nil
		},
		compare: func(_ context.Context, k, seen, before string) (bool, error) {
			ops = append(ops, "restore "+k)
			if vals[k] != seen {
				return false, nil
			}
			vals[k] = before
			return true, nil
		},
	}
	if err := s.apply(context.Background(), &j, io); err == nil || strings.Join(ops, ",") != "volume,app,restore volume" || vals["volume"] != "10" {
		t.Fatalf("%v %v %v", err, ops, vals)
	}
	if j.Steps[1].Outcome != "unknown" {
		t.Fatal("write after lost reply was treated as known")
	}
}

func TestActivityLock(t *testing.T) {
	sandbox(t, "")

	out := []string{"lg-den", "linked-bar"}
	ctx, stop := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer stop()
	unlock, err := lockActivity(context.Background(), out)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if done, err := lockActivity(ctx, []string{"linked-bar"}); err == nil {
		done()
		t.Fatal("second owner entered")
	}
	if done, err := lockActivity(context.Background(), []string{"independent"}); err != nil {
		t.Fatal(err)
	} else {
		done()
	}

}

func TestActivitySharedOutputReservation(t *testing.T) {
	sandbox(t, "")
	j := activityStore("room")
	logged := activityLog{TV: "room", ID: "first", Outputs: []string{"A", "B"}}
	if err := j.reserve(&logged); err != nil {
		t.Fatal(err)
	}
	other := activityStore("second")
	if err := other.reserve(&activityLog{TV: "second", Outputs: []string{"C", "B"}}); err == nil {
		t.Fatal("shared output claimed twice")
	}
	if err := other.reserve(&activityLog{TV: "second", Outputs: []string{"C"}}); err != nil {
		t.Fatal(err)
	}
}

func TestActivityIntentRejectsRetarget(t *testing.T) {
	sandbox(t, "")
	j := activityLog{TV: "den", Generation: "first", Steps: []activityStep{{Field: "app", Wanted: "movie"}}}
	seen := false
	reads := 0
	effect := activityIO{
		read: func(context.Context, string) (string, error) {
			if seen {
				t.Fatal("read the new device")
			}
			seen = true
			return "live", nil
		},
		write: func(context.Context, string, string) error { t.Fatal("retargeted command"); return nil },
		generation: func() string {
			reads++
			if seen {
				return "another"
			}
			return "first"
		},
		check: func(string, string) error { return nil },
	}
	if err := activityStore("den").apply(context.Background(), &j, effect); err == nil {
		t.Fatal("ran after a change")
	}
}

func TestActivityNameRedaction(t *testing.T) {
	sandbox(t, "")
	for _, words := range [][]string{{"vol", "+8"}, {"input", "--id", "hdmi\x1b[5m"}, {"app", "https://name@ctld.example/secret"}, {"wait", "61"}, {"activity", "stop"}, {"type", "foo"}} {
		if _, err := activityAction(words); err == nil {
			t.Error("accepted unsafe property", words[0])
		}
	}
}

func TestActivityInterruptedIntentIsNeverReplayed(t *testing.T) {
	sandbox(t, "")
	j := activityLog{TV: "den", Generation: "ready", Steps: []activityStep{{Field: "app", Wanted: "player"}}}
	store := activityStore("den")
	ctx, abort := context.WithCancel(context.Background())
	io := activityIO{generation: func() string { return "ready" }, read: func(context.Context, string) (string, error) { abort(); return "old", nil },
		check: func(string, string) error { return nil },
		write: func(context.Context, string, string) error { t.Fatal("wrote after cancellation"); return nil }}
	if err := store.apply(ctx, &j, io); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	current, err := store.load()
	if err != nil || current == nil || !current.pending() {
		t.Fatalf("unrecorded intent: %v", err)
	}
	if err := store.undo(context.Background(), current, io, true); err != nil {
		t.Fatal(err)
	}
}

func TestActivityRejectsTamperedPlan(t *testing.T) {
	sandbox(t, "")
	s := activityStore("den")
	j := activityLog{ID: "id", TV: "den", Generation: "ok", Steps: []activityStep{{Field: "volume", Outcome: "confirmed", Before: "15", Applied: "23"}}}
	if err := s.save(&j); err != nil {
		t.Fatal(err)
	}
	f, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path, []byte(strings.Replace(string(f), "15", "16", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.load(); err == nil {
		t.Fatal("edited effect journal was accepted")
	}
}

func TestActivityChangedConfigurationKeepsJournal(t *testing.T) {
	sandbox(t, "")
	s := activityStore("den")
	j := activityLog{TV: "den", Generation: "first", Steps: []activityStep{{Field: "volume", Before: "10", Applied: "30", Outcome: "confirmed"}}}
	writeCount := 0
	a := activityIO{generation: func() string { return "first" },
		read:  func(context.Context, string) (string, error) { return "30", nil },
		check: func(string, string) error { return errors.New("quiet hours") },
		write: func(context.Context, string, string) error { writeCount++; return nil }}
	if err := s.undo(context.Background(), &j, a, true); err == nil || !j.remaining() || writeCount != 0 {
		t.Fatalf("%v %v", err, j)
	}
}

func TestActivityVolumeUsesWriterLock(t *testing.T) {
	sandbox(t, "")
	target := device.AudioTarget{Output: "tv", Info: device.Info{Name: "room", Host: "127.0.0.1"}}
	entered, done := make(chan struct{}), make(chan error, 1)
	err := (activityIO{outputs: []device.AudioTarget{target}}).guard(context.Background(), "volume", func(ctx context.Context) error {
		go func() {
			close(entered)
			done <- target.WithVolumePolicy(context.Background(), func(context.Context) error { return nil })
		}()
		<-entered
		select {
		case err := <-done:
			t.Fatalf("competing writer ran during restore: %v", err)
		case <-time.After(70 * time.Millisecond):
		}
		if err := target.WithVolumePolicy(ctx, func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("writer didn't get its turn")
	}
}

func TestActivityStopNeverTurnsOffTV(t *testing.T) {
	sandbox(t, "")
	var actions int
	s := activityStore("den")
	j := activityLog{TV: "den", Generation: "saved", Steps: []activityStep{{Field: "power", Before: "off", Applied: "on", Outcome: "confirmed"}}}
	q := activityIO{generation: func() string { return "saved" }, read: func(context.Context, string) (string, error) { return "on", nil }, write: func(context.Context, string, string) error { actions++; return nil }}
	if err := s.undo(context.Background(), &j, q, true); err != nil || actions > 0 {
		t.Fatal("turned the TV off")
	}
}

func TestActivityRejectsLinkedStateDirectory(t *testing.T) {
	sandbox(t, "")
	s := activityStore("room")
	outside := t.TempDir()
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.load(); err == nil {
		t.Fatal("followed a journal symlink")
	}
	if err := s.save(&activityLog{TV: "room"}); err == nil {
		t.Fatal("wrote outside state")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal(err, "unexpected write")
	}
}

func TestActivityUnknownOutcomeAfterConfirmationRead(t *testing.T) {
	sandbox(t, "")
	s := activityStore("den")
	j := activityLog{TV: "den", Generation: "old", Steps: []activityStep{{Field: "app", Wanted: "new"}}}
	ctx := context.Background()
	seen := "old"
	answers := 0
	a := activityIO{generation: func() string { return "old" },
		read: func(context.Context, string) (string, error) {
			answers++
			if answers > 1 {
				return "", errors.New("connection lost")
			}
			return seen, nil
		},
		check: func(string, string) error { return nil },
		write: func(context.Context, string, string) error {
			if seen != "old" {
				t.Fatal("replayed")
			}
			seen = "new"
			return nil
		}}
	if err := s.apply(ctx, &j, a); err == nil {
		t.Fatal("accepted an unconfirmed action")
	}
	old, err := s.load()
	if err != nil || !old.pending() || old.Steps[0].Outcome != "unknown" {
		t.Fatal("crash record", err)
	}
	if err = s.undo(ctx, old, a, true); err != nil {
		t.Fatal(err)
	}
	if seen != "new" || answers != 2 {
		t.Fatal("uncertain step was replayed")
	}
}

func TestActivityChangedProgramIsNotRestored(t *testing.T) {
	sandbox(t, "")
	s := activityStore("den")
	j := activityLog{ID: "saved", TV: "den", Generation: "first", Steps: []activityStep{{Field: "app", Before: "live", Wanted: "movie", Applied: "movie", Outcome: "confirmed"}}}
	x := activityIO{
		generation: func() string { return "first" },
		read:       func(context.Context, string) (string, error) { return "kids", nil },
		write:      func(context.Context, string, string) error { t.Fatal("manual setting was overwritten"); return nil },
	}
	if err := s.undo(context.Background(), &j, x, true); err != nil || j.remaining() {
		t.Fatalf("new program was claimed: %v", err)
	}
}

func TestActivitySharesRoomsOnlyAcrossIndependentDevices(t *testing.T) {
	sandbox(t, "")
	s := activityStore("den")
	held := activityLog{TV: "den", ID: "one", Outputs: []string{"physical-tv", "shared-audio"}}
	if err := s.reserve(&held); err != nil {
		t.Fatal(err)
	}
	if err := activityStore("kitchen").reserve(&activityLog{TV: "kitchen", ID: "two", Outputs: []string{"other-tv", "shared-audio"}}); err == nil {
		t.Fatal("claimed same speaker twice")
	}
	if err := activityStore("loft").reserve(&activityLog{TV: "loft", ID: "three", Outputs: []string{"theatre"}}); err != nil {
		t.Fatal(err)
	}
}

func TestActivitySceneNamesAreSafeToPrint(t *testing.T) {
	for _, n := range []string{"../news", "..", "movie\rnotes", "den\x1b[2J", "movie/1", "-h", "movie\x00"} {
		if isActivityName(n) {
			t.Errorf("unsafe scene %q", n)
		}
	}
}

func TestActivitySystemControlsSerialize(t *testing.T) {
	sandbox(t, "")
	ctx := context.Background()
	dest := device.AudioTarget{Output: "speaker", Info: device.Info{Host: "127.0.0.1"}}
	entered := make(chan struct{})
	saved := make(chan struct{})
	failed := make(chan error, 1)
	a := activityIO{
		outputs:    []device.AudioTarget{dest},
		generation: func() string { return "one" }, check: func(string, string) error { return nil },
		read: func(context.Context, string) (string, error) {
			select {
			case <-entered:
				return "7", nil
			default:
				close(entered)
				<-saved
				return "10", nil
			}
		},
		write: func(context.Context, string, string) error { return nil },
	}
	j := activityLog{TV: "den", Generation: "one", Steps: []activityStep{{Field: "volume", Wanted: "7"}}}
	go func() {
		failed <- activityStore("den").apply(ctx, &j, a)
	}()
	select {
	case err := <-failed:
		t.Fatal(err)
	case <-entered:
	}
	writer := make(chan bool, 1)
	go func() {
		e := dest.WithVolumePolicy(ctx, func(ctx context.Context) error { return nil })
		writer <- e == nil
	}()
	select {
	case <-writer:
		close(saved)
		t.Fatal("overlapping write")
	case <-time.After(50 * time.Millisecond):
	}
	close(saved)
	if err := <-failed; err != nil {
		t.Fatal(err)
	}
	if !<-writer {
		t.Fatal("writer failed")
	}
}

type conditionalActivityTV struct {
	device.Session
	level string
}

func (s *conditionalActivityTV) RestoreIfUnchanged(_ context.Context, key, expected, old string) (bool, error) {
	if key != "volume" || s.level != expected {
		return false, nil
	}
	s.level = old
	return true, nil
}

func TestActivityDriverCanRejectAHandheldChange(t *testing.T) {
	tv := &conditionalActivityTV{level: "21"}
	ops := (&activityTarget{session: tv}).ops(nil)
	if ops.compare == nil {
		t.Fatal("driver's conditional restore was ignored")
	}
	if ok, err := ops.compare(context.Background(), "volume", "30", "15"); ok || err != nil || tv.level != "21" {
		t.Fatal("changed a newer level")
	}
	if ok, err := ops.compare(context.Background(), "volume", "21", "15"); !ok || err != nil || tv.level != "15" {
		t.Fatal("did not restore the owned change")
	}
}

func TestActivityRecoverOtherConfirmedChangesAfterARefusal(t *testing.T) {
	sandbox(t, "")
	s := activityStore("den")
	j := activityLog{TV: "den", Generation: "ours", Steps: []activityStep{
		{Field: "app", Before: "live", Applied: "player", Outcome: "confirmed"},
		{Field: "volume", Before: "45", Applied: "20", Outcome: "confirmed"},
	}}
	app := "player"
	a := activityIO{generation: func() string { return "ours" },
		read: func(_ context.Context, k string) (string, error) {
			if k == "app" {
				return app, nil
			}
			return "20", nil
		},
		check: func(k, v string) error {
			if k == "volume" {
				return errors.New("above the new cap")
			}
			return nil
		},
		compare: func(_ context.Context, k, seen, before string) (bool, error) {
			if k != "app" {
				t.Fatal("bypassed the cap")
			}
			app = before
			return true, nil
		}}
	if err := s.undo(context.Background(), &j, a, false); err == nil || app != "live" || !j.Steps[1].owned() {
		t.Fatalf("independent recovery: %v, %v", err, j.Steps)
	}
}
