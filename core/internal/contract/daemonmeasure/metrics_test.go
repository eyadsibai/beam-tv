//go:build linux

package daemonmeasure

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedSnapshot(t *testing.T) {
	path := t.TempDir() + "/snapshot.json"
	now := time.Unix(123, 0)
	var calls atomic.Int32
	fetch := func() (json.RawMessage, error) {
		calls.Add(1)
		return json.RawMessage(`{"power":"Active","volume":12}`), nil
	}
	// Two readers requesting the same snapshot concurrently must share one fetch.
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := cachedRead(path, func() time.Time { return now }, fetch)
			if err != nil || !json.Valid(data) {
				t.Errorf("snapshot read failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("two readers fetched %d times, want one", got)
	}
	now = now.Add(3 * time.Second)
	if _, err := cachedRead(path, func() time.Time { return now }, fetch); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("expired snapshot did not fetch again: %d", got)
	}
}

func TestNearestRank(t *testing.T) {
	durations := []time.Duration{5, 1, 2, 4, 3}
	if got := percentile(durations, 0.5); got != 3 {
		t.Errorf("median=%v, want 3ns", got)
	}
	if got := percentile(durations, 0.95); got != 5 {
		t.Errorf("p95=%v, want 5ns", got)
	}
	if durations[0] != 5 {
		t.Fatal("percentile changed input")
	}
}
