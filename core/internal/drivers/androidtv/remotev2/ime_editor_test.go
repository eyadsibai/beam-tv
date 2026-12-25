package remotev2

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/pbwire"
)

func TestEditorAnnouncementInvalidatesAnEarlierReadySnapshot(t *testing.T) {
	r, v := pipeRemote(t, nil)
	// A ping response proves the preceding field status has reached the reader.
	v.say(golden(t, "tv-ime-key-inject-field"), golden(t, "tv-ping"))
	v.expect("client-ping-response")
	old := r.State()
	if !old.FieldSeen || !old.FieldAnnounced || old.FieldUpdated.IsZero() {
		t.Fatalf("first editor not observed: %+v", old)
	}
	v.say(golden(t, "tv-ime-show"), golden(t, "tv-ping"))
	v.expect("client-ping-response")
	fresh := r.State()
	if !fresh.FieldUpdated.After(old.FieldUpdated) || fresh.FieldCounter != old.FieldCounter || fresh.ImeCounter != old.ImeCounter {
		t.Fatalf("a renewed show must invalidate even identical counters: old=%+v fresh=%+v", old, fresh)
	}
	// Do not give the socket a reader: an edit to the stale editor would
	// block rather than returning the explicit not-sent error.
	done := make(chan error, 1)
	go func() { done <- r.SendTextToField("hello wörld", old.FieldUpdated) }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrEditorChanged) {
			t.Fatalf("stale snapshot: %v", err)
		}
	case <-time.After(5 * time.Second):
		v.c.Close()
		<-done
		t.Fatal("attempted to write to the old editor")
	}
	// Persistent remotes still send directly, with the same fixture bytes and
	// no settling interval after the renewed field status.
	go func() { done <- r.SendText("hello wörld") }()
	v.expect("client-ime-batch-edit")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	v.say(golden(t, "tv-ime-key-inject"), golden(t, "tv-ping"))
	v.expect("client-ping-response")
	if st := r.State(); st.FieldSeen || !st.FieldAnnounced {
		t.Fatalf("lost editor must retain its history: %+v", st)
	}
}

func TestLegacyEditorFallbackRequiresAnUnannouncedField(t *testing.T) {
	r, v := pipeRemote(t, nil)
	v.say(golden(t, "tv-ime-key-inject"), golden(t, "tv-ping"))
	v.expect("client-ping-response")
	done := make(chan error, 1)
	go func() { done <- r.SendTextToField("legacy edit", time.Time{}) }()
	// Read the legacy edit concurrently, so an unexpected immediate refusal
	// is observable rather than showing up as a stalled fixture.
	frame := make(chan []byte, 1)
	go func() {
		b, _ := pbwire.ReadFrame(v.r, maxFrame)
		frame <- b
	}()
	select {
	case err := <-done:
		if err != nil {
			v.c.Close()
			<-frame
			t.Fatalf("legacy receiver refused: %v", err)
		}
	case <-time.After(5 * time.Second):
		v.c.Close()
		<-done
		<-frame
		t.Fatal("legacy edit stalled")
	}
	if got, want := <-frame, imeBatchEdit(1, 0, "legacy edit"); !bytes.Equal(got, want) {
		t.Fatalf("wrong legacy wire bytes: %x, want %x", got, want)
	}
	v.say(golden(t, "tv-ime-key-inject-field"), golden(t, "tv-ping"))
	v.expect("client-ping-response")
	// A field arrived after the caller had selected the legacy fallback.
	// That new editor is not yet known to be ready.
	go func() { done <- r.SendTextToField("legacy edit", time.Time{}) }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrEditorChanged) {
			t.Fatalf("late field: %v", err)
		}
	case <-time.After(5 * time.Second):
		v.c.Close()
		<-done
		t.Fatal("attempted to write a legacy edit to a newly announced editor")
	}
}
