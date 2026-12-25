package pair

import (
	"path/filepath"
	"testing"
	"time"
)

func TestTheWaitForASilentTV(t *testing.T) {
	file := filepath.Join(t.TempDir(), "living.samsung-token")
	start := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	is := func(when string, after time.Duration, want bool) {
		t.Helper()
		if got := WaitForSilent(file, "k", "10.0.0.1", start.Add(after)); got != want {
			t.Errorf("%s, after %v: it waits: %t", when, after, got)
		}
	}
	silent := func(after time.Duration) { Silent(file, "k", "10.0.0.1", start.Add(after)) }
	is("at first", 0, false)
	silent(0)
	silent(5 * time.Second) // another program asked at the same time: no second silence
	is("silent once", 59*time.Second, true)
	is("silent once", time.Minute, false)
	silent(time.Minute)
	is("silent again", 10*time.Minute, true)
	is("silent again", 11*time.Minute, false)
	silent(11 * time.Minute)
	is("and again", 20*time.Minute, true)
	is("and again", 21*time.Minute, false)
	silent(5 * time.Hour) // long after: it may only be starting now
	is("hours later", 5*time.Hour+59*time.Second, true)
	is("hours later", 5*time.Hour+time.Minute, false)
	if WaitForSilent(file, "k", "10.0.0.2", start.Add(5*time.Hour)) || WaitForSilent(file, "k2", "10.0.0.1", start.Add(5*time.Hour)) {
		t.Error("another address or key waits too")
	}
	Answered(file)
	is("answered", 5*time.Hour, false)
}
