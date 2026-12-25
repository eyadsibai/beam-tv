package androidtv

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// The TV can advertise the old editor before Android finishes reattaching its
// input method on a new connection. Require an unchanged field for half of the
// two-second settle budget: the SDK's observed reattachment took about a second.
// A renewed field status restarts this interval, including the same counters.
// Long-lived remotes continue to send edits immediately through session.text.
var editorReady = func(st remotev2.State) bool {
	return st.FieldSeen && time.Since(st.FieldUpdated) >= settleWait/2
}

// waitForEditor retains the actual ready snapshot so sending can refuse an
// editor change in between. A receiver that never advertises a field keeps the
// legacy fallback; one that loses a field must not receive an ambiguous edit.
func (s *session) waitForEditor(ctx context.Context) (remotev2.State, bool) {
	var observed remotev2.State
	started := time.Now()
	debug := rimokonlog.Debugging()
	// An announcement up to two seconds in gets a full quiet second.
	// Renewals restart that quiet interval but never move the outer limit.
	// Compare the field timestamp too, so a late poll cannot accept a field
	// that only settled beyond the limit.
	firstBy := started.Add(settleWait)
	end := firstBy
	ready := false
	for {
		st := s.r.State()
		if debug && st.FieldUpdated != observed.FieldUpdated {
			logEditor("observed", st, time.Since(started))
		}
		observed = st
		if st.FieldAnnounced {
			end = firstBy.Add(settleWait / 2)
		}
		ready = editorReady(st) && !st.FieldUpdated.After(firstBy)
		if ready || ctx.Err() != nil || !time.Now().Before(end) {
			break
		}
		sleep(ctx, min(pollEvery, time.Until(end)))
	}
	if debug {
		action := "deadline"
		if ready {
			action = "ready"
		}
		logEditor(action, observed, time.Since(started))
	}
	return observed, ready
}

// logEditor records counters and timings only: no editor content, app, host,
// credentials or outgoing text.
func logEditor(action string, st remotev2.State, elapsed time.Duration) {
	age := int64(-1)
	if !st.FieldUpdated.IsZero() {
		age = time.Since(st.FieldUpdated).Milliseconds()
	}
	rimokonlog.LogSafe("beam-core", "DEBUG", fmt.Sprintf("androidtv: IME %s ime=%d field=%d focused=%t wait_ms=%d age_ms=%d",
		action, st.ImeCounter, st.FieldCounter, st.FieldSeen, elapsed.Milliseconds(), age), "")
}

func (s *session) textToEditor(text string, field remotev2.State) error {
	updated := field.FieldUpdated
	if !field.FieldSeen {
		updated = time.Time{}
	}
	err := s.r.SendTextToField(text, updated)
	if errors.Is(err, remotev2.ErrEditorChanged) {
		return device.Wrap(device.ErrCantDo, "", err)
	}
	s.pressed.Store(true)
	if err != nil {
		return s.lost(err)
	}
	return nil
}
