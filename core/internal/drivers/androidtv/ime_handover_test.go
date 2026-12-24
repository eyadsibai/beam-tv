package androidtv

import (
	"context"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
)

// A paired receiver can initially advertise the old, still nonzero editor
// counters. The new connection starts the input-method handover, during which
// edits are silently discarded. A new editor in the same app then takes over.
func TestTypingWaitsForReplacementEditorOnSavedKeyReuse(t *testing.T) {
	sim, d := aTV(t, nil)
	open(t, d).Close()
	before := sim.State()
	settleWait = 2 * time.Second
	set(t, sim, map[string]any{"app": "com.example.search", "ime_field": true, "ime_handover": true})

	stale, absent := make(chan struct{}), make(chan struct{})
	absentSeen := absent
	staleObservations := 0
	previous := editorReady
	t.Cleanup(func() { editorReady = previous })
	editorReady = func(st remotev2.State) bool {
		if st.FieldSeen && st.FieldCounter == 1 {
			staleObservations++
			if staleObservations == 2 {
				close(stale)
			}
		} else if !st.FieldSeen && staleObservations >= 2 && absent != nil {
			close(absent)
			absent = nil
		}
		return previous(st)
	}
	ctx, cancel := context.WithTimeout(bg, 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.TypeText(ctx, "beam test", false, false) }()
	defer func() {
		cancel()
		if done != nil {
			<-done
		}
	}()
	select {
	case <-stale:
	case err := <-done:
		done = nil
		t.Fatalf("typing completed on the stale editor: %v; edits=%+v, applied=%d", err, sim.State().Edits, sim.State().AppliedEdits)
	case <-ctx.Done():
		t.Fatal("typing never observed the stale editor")
	}
	if got := sim.State().Edits; len(got) != 0 {
		t.Fatalf("edit sent before handover: %+v", got)
	}
	// Wait for the old editor to disappear before the same app advertises its
	// replacement, with a different field counter.
	set(t, sim, map[string]any{"ime_field": false})
	select {
	case <-absentSeen:
	case <-ctx.Done():
		t.Fatal("typing never observed the invalid editor")
	}
	set(t, sim, map[string]any{"ime_field": true, "ime_field_counter": 2, "ime_handover": false})
	if err := <-done; err != nil {
		done = nil
		t.Fatal(err)
	}
	done = nil
	after := sim.State()
	if len(after.Edits) != 1 || after.Edits[0].FieldCounter != 2 || after.Edits[0].Text != "beam test" || after.Edits[0].ImeCounter != after.IMECounter || after.AppliedEdits != 1 {
		t.Fatalf("wanted one applied edit with the replacement counters: %+v, applied=%d", after.Edits, after.AppliedEdits)
	}
	if after.PairRequests != before.PairRequests || after.Paired != before.Paired || after.Connections != before.Connections+1 {
		t.Fatal("typing did not reuse the saved key on one new connection")
	}
}

func TestTypingDoesNotSendWhenAnAnnouncedEditorDisappears(t *testing.T) {
	sim, d := aTV(t, nil)
	set(t, sim, map[string]any{"ime_field": true, "ime_handover": true})
	settleWait = 2 * time.Second
	seen := make(chan struct{})
	previous := editorReady
	t.Cleanup(func() { editorReady = previous })
	observations := 0
	editorReady = func(st remotev2.State) bool {
		if st.FieldSeen {
			observations++
			if observations == 2 {
				close(seen)
			}
		}
		return previous(st)
	}
	ctx, cancel := context.WithTimeout(bg, 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.TypeText(ctx, "beam test", true, false) }()
	defer func() {
		cancel()
		if done != nil {
			<-done
		}
	}()
	select {
	case <-seen:
	case err := <-done:
		done = nil
		t.Fatalf("typing returned before waiting for the editor to settle: %v", err)
	case <-ctx.Done():
		t.Fatal("typing never observed the editor")
	}
	set(t, sim, map[string]any{"ime_field": false})
	err := <-done
	done = nil
	if err == nil || err.Error() != "the TV's text field changed while connecting; focus it and try again" {
		t.Fatalf("want changed-editor refusal, got %v", err)
	}
	if st := sim.State(); len(st.Edits) != 0 || len(st.Keys) != 0 {
		t.Fatalf("sent text or Enter after the editor disappeared: %+v %+v", st.Edits, st.Keys)
	}
}

func TestTypingKeepsLegacyNoEditorFallback(t *testing.T) {
	sim, d := aTV(t, nil)
	settleWait = 200 * time.Millisecond
	started := time.Now()
	if err := d.TypeText(bg, "beam test", false, false); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) < settleWait {
		t.Fatal("sent before waiting for the receiver's editor")
	}
	if st := sim.State(); len(st.Edits) != 1 || st.Edits[0].Text != "beam test" {
		t.Fatalf("want one legacy edit, got %+v", st.Edits)
	}
}

// Drive the simulator relative to the first poll, not to pairing or dialing.
// A late, stable field gets its full quiet interval. A later change must not
// extend the overall deadline or produce an edit on the old field.
func TestTypingLateEditor(t *testing.T) {
	for _, tc := range []struct {
		name             string
		after            time.Duration
		replace, changes bool
	}{
		{"first", 1300 * time.Millisecond, false, false},
		{"replacement", 1700 * time.Millisecond, true, false},
		{"still_changing", 1300 * time.Millisecond, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sim, d := aTV(t, nil)
			open(t, d).Close()
			settleWait = 2 * time.Second
			set(t, sim, map[string]any{"ime_field": tc.replace, "ime_handover": tc.replace})
			orig := editorReady
			t.Cleanup(func() { editorReady = orig })
			var start, changed time.Time
			lost, announced := false, false
			counter := 2
			editorReady = func(st remotev2.State) bool {
				if start.IsZero() {
					start = time.Now()
				}
				switch {
				case tc.replace && st.FieldSeen && !lost:
					lost = true
					set(t, sim, map[string]any{"ime_field": false})
				case !announced && time.Since(start) >= tc.after:
					announced = true
					changed = time.Now()
					set(t, sim, map[string]any{"ime_field": true, "ime_field_counter": counter, "ime_handover": false})
				case tc.changes && announced && time.Since(changed) > 250*time.Millisecond:
					counter++
					changed = time.Now()
					set(t, sim, map[string]any{"ime_field_counter": counter})
				}
				return orig(st)
			}
			ctx, cancel := context.WithTimeout(bg, 6*time.Second)
			defer cancel()
			err := d.TypeText(ctx, "late editor", false, false)
			if !announced || lost != tc.replace {
				t.Fatal("editor transition was not exercised")
			}
			s := sim.State()
			if tc.changes {
				if err == nil || err.Error() != remotev2.ErrEditorChanged.Error() || len(s.Edits) > 0 || time.Since(start) < 3*time.Second {
					t.Fatalf("expected bounded editor refusal, elapsed=%v edits=%d err=%v", time.Since(start), len(s.Edits), err)
				}
				return
			}
			if err != nil || len(s.Edits) != 1 || s.AppliedEdits != 1 || s.Edits[0].FieldCounter != 2 || time.Since(changed) < settleWait/2 {
				t.Fatalf("late stable field: elapsed=%v applied=%d edits=%d err=%v", time.Since(start), s.AppliedEdits, len(s.Edits), err)
			}
		})
	}
}
