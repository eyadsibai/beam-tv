package recent

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRecentEncodedUserinfoAndQueryKeyNeverListed(t *testing.T) {
	for _, tc := range []struct{ name, ref, title string }{
		{"encoded password", "https://viewer:private%3Acredential@media.example.invalid/watch", "Film private%3Acredential"},
		{"encoded username", "https://private%3Aviewer:credential@media.example.invalid/watch", "Film private%3Aviewer"},
		{"raw username encoding", "https://%70rivate-viewer:credential@media.example.invalid/watch", "Film %70rivate-viewer"},
		{"raw password encoding", "https://viewer:%70rivate-credential@media.example.invalid/watch", "Film %70rivate-credential"},
		{"bare query secret", "https://media.example.invalid/watch?opaque-credential&mode=full", "Film opaque-credential"},
		{"encoded query key", "https://media.example.invalid/watch?%6Fpaque-credential&mode=full", "Film %6Fpaque-credential"},
		{"decoded query key", "https://media.example.invalid/watch?opaque%3Acredential&mode=full", "Film opaque:credential"},
		{"raw query value", "https://media.example.invalid/watch?token=private%20credential&mode=full", "Film private%20credential"},
		{"encoded fragment key", "https://media.example.invalid/watch#%6Fpaque-credential&mode=full", "Film %6Fpaque-credential"},
		{"noncanonical escaped query value", "https://media.example.invalid/watch?token=private%2Dcredential", "Film private%2Dcredential"},
		{"noncanonical escaped password", "https://viewer:private%2Dcredential@media.example.invalid/watch", "Film private%2Dcredential"},
		{"noncanonical escaped fragment value", "https://media.example.invalid/watch#token=private%2Dcredential", "Film private%2Dcredential"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			enable(t, s)
			confirm(t, start(t, s, Source{Kind: "url", Ref: tc.ref, Title: tc.title}), den)
			if snapshot(t, s).Items[0].Title != "Online video" {
				t.Fatal("private URL component leaked into list title")
			}
		})
	}
}

func TestRecentClearDoesNotResurrectConfirmedPlay(t *testing.T) {
	for _, tc := range []struct {
		name            string
		populate, purge bool
	}{
		{"populated clear", true, false},
		{"empty clear", false, false},
		{"populated purge", true, true},
		{"empty purge", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			s.now = func() time.Time { return now }
			enable(t, s)
			if tc.populate {
				confirm(t, start(t, s, media()), den)
			}
			// A confirmation has already captured its event time, but has not
			// yet obtained the session or store lock.
			eventTime := now.Add(time.Second)
			pending := start(t, s, media())
			captured := make(chan struct{})
			var signal sync.Once
			s.now = func() time.Time { signal.Do(func() { close(captured) }); return eventTime }
			pending.mu.Lock()
			done := make(chan error, 1)
			go func() { done <- pending.Confirm(t.Context(), hall) }()
			select {
			case <-captured:
			case <-time.After(3 * time.Second):
				pending.mu.Unlock()
				<-done
				t.Fatal("confirmation did not capture the original event time")
			}
			// Clear or purge in another Store (same state directory).
			other := New(filepath.Dir(s.dir))
			clearTime := eventTime.Add(time.Second)
			other.now = func() time.Time { return clearTime }
			var err error
			if tc.purge {
				err = other.SetEnabled(t.Context(), true, true)
			} else {
				err = other.Clear(t.Context())
			}
			pending.mu.Unlock()
			pendingErr := <-done
			must(t, err)
			must(t, pendingErr)
			if got := snapshot(t, other); !got.Enabled || len(got.Items) != 0 {
				t.Fatal("cleared history resurrected an earlier confirmed play")
			}
			clearTime = clearTime.Add(time.Second)
			confirm(t, start(t, other, media()), den)
			if got := snapshot(t, other); !got.Enabled || len(got.Items) != 1 {
				t.Fatal("new confirmation after clear was not recorded")
			}
		})
	}
}

func TestRecentDisablePurgeKeepsClearWatermark(t *testing.T) {
	s := fixture(t)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	enable(t, s)
	now = now.Add(time.Second)
	must(t, s.SetEnabled(t.Context(), false, true))
	// Re-enable at the same clock reading: a confirmation from the purge
	// boundary is ambiguous and cannot be used to recreate cleared history.
	enable(t, s)
	confirm(t, start(t, s, media()), den)
	if len(snapshot(t, s).Items) != 0 {
		t.Fatal("purged history allowed a confirmation at its boundary")
	}
	now = now.Add(time.Second)
	confirm(t, start(t, s, media()), hall)
	if len(snapshot(t, s).Items) != 1 {
		t.Fatal("post-purge new play was not recorded")
	}
}

func TestRecentAtomicReplacement(t *testing.T) {
	s := fixture(t)
	enable(t, s)
	confirm(t, start(t, s, media()), den)
	old, err := os.Open(s.path())
	must(t, err)
	defer old.Close()
	prior, err := io.ReadAll(old)
	must(t, err)
	confirm(t, start(t, s, media()), hall)
	_, err = old.Seek(0, 0)
	must(t, err)
	retained, err := io.ReadAll(old)
	must(t, err)
	current, err := os.ReadFile(s.path())
	must(t, err)
	if !bytes.Equal(prior, retained) || bytes.Equal(prior, current) {
		t.Fatal("replacement mutated already-open private snapshot")
	}
}

func TestRecentMalformedLibraryAddressDoesNotExposePartialCredentials(t *testing.T) {
	s := fixture(t)
	enable(t, s)
	src := Source{
		Kind: "library", Ref: "library:cinema:item",
		LibraryServer: "https://viewer:private%zz@media.example.invalid/watch",
		Title:         "Film private",
	}
	confirm(t, start(t, s, src), den)
	if snapshot(t, s).Items[0].Title != "Library video" {
		t.Fatal("malformed library address allowed partial private text in title")
	}
}

func TestRecentClearWatermarkDoesNotMoveBack(t *testing.T) {
	s := fixture(t)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := base
	s.now = func() time.Time { return now }
	enable(t, s)
	now = base.Add(3 * time.Second)
	must(t, s.Clear(t.Context()))
	// A clock adjustment cannot undo the latest clear boundary.
	now = base.Add(time.Second)
	must(t, s.Clear(t.Context()))
	now = base.Add(2 * time.Second)
	confirm(t, start(t, s, media()), den)
	if len(snapshot(t, s).Items) != 0 {
		t.Fatal("an earlier clear time reopened deleted history")
	}
	now = base.Add(4 * time.Second)
	confirm(t, start(t, s, media()), hall)
	if len(snapshot(t, s).Items) != 1 {
		t.Fatal("new confirmation was blocked")
	}
}
