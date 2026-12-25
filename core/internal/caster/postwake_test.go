package caster

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
)

// Discovery answers are not proof that a renderer will take a video. A
// load refusal after the TV has woken must be reported distinctly from
// a failed discovery, and must not wake it or replay the load unsolicited.
func TestPostWakeCasterDiscoveryAndLoadAreSeparate(t *testing.T) {
	k := newTable(t)
	const host = "192.0.2.1" // the module's stand-in TV; no device is contacted
	tv := k.tvs[host]
	k.finder.kind = func(string) string { return "lg" }
	k.prep.kind = k.finder.kind
	var discoveries atomic.Int32
	k.finder.dlna = func(_ context.Context, address string, _ int) (screen, error) {
		if address != host {
			return nil, errors.New("unexpected renderer address")
		}
		discoveries.Add(1)
		return tv, nil
	}
	film := k.film("postwake.mp4")
	tv.refuse = errors.New("The TV refused the video")
	// The second attempt is also explicitly requested while its refusal
	// persists: neither attempt may have caused an automatic wake or load.
	for range 2 {
		k.do("play", on(host), film)
		k.settle()
		k.is("error", "The TV refused the video")
		if got := text(k.Status().State.Get("message")); got != "The TV refused the video" {
			t.Errorf("status error category = %q", got)
		}
		k.told(tv, "load")
		if len(k.runs) != 0 {
			t.Fatalf("a responsive but refusing renderer caused %q", k.runs)
		}
	}
	// It is the fixture that becomes ready. A separate user command may
	// now play the same file, even using the already discovered renderer.
	tv.refuse = nil
	k.do("play", on(host), film)
	k.settle()
	k.is("starting", "Starting on the TV…")
	k.after(time.Second) // it says TRANSITIONING while it loads, as an LG does (#629)
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("playing", "")
	k.told(tv, "load")
	if discoveries.Load() != 1 || len(k.runs) != 0 {
		t.Errorf("discoveries %d, wake commands %q, want one discovery and no wake", discoveries.Load(), k.runs)
	}
}

// Where discovery itself initially fails, the existing finder asks for
// wake and wait-tv, then retries discovery once. Record exact calls with
// a fake renderer and explicit barrier instead of wall-clock delays.
func TestPostWakeCasterDiscoveryRetriesOnce(t *testing.T) {
	for _, recovered := range []bool{true, false} {
		name := "readable after wake"
		if !recovered {
			name = "persistent discovery failure"
		}
		t.Run(name, func(t *testing.T) {
			k := newTable(t)
			const host = "192.0.2.1"
			var calls []string
			ready := false
			unavailable := errors.New("fixture renderer unavailable")
			k.finder.kind = func(string) string { return "lg" }
			k.finder.dlna = func(_ context.Context, address string, _ int) (screen, error) {
				calls = append(calls, "discovery "+address)
				if !ready {
					return nil, unavailable
				}
				return k.tvs[host], nil
			}
			k.finder.beam = func(_ context.Context, name, _ string, _ time.Duration, args ...string) bool {
				calls = append(calls, append([]string{name}, args...)...)
				if slices.Equal(args, []string{"wait-tv", "45"}) {
					ready = recovered
				}
				return true
			}
			k.finder.settle = 0
			got, err := k.finder.find(t.Context(), tv{name: "living", host: host, via: "dlna"}, func(string) {})
			if recovered {
				if err != nil || got == nil || got.screen == nil {
					t.Fatalf("discovery after wake: %v, %v", got, err)
				}
			} else if !errors.Is(err, unavailable) || got != nil {
				t.Fatalf("persistent discovery: %v, %v", got, err)
			}
			want := []string{"discovery " + host, "living", "tv", "on", "living", "wait-tv", "45", "discovery " + host}
			if !slices.Equal(calls, want) {
				t.Errorf("calls %q, want %q", calls, want)
			}
			k.told(k.tvs[host]) // discovering a renderer never loads a video
		})
	}
}

func TestPostWakeLGMissingRendererHasABoundedDeadline(t *testing.T) {
	k := newTable(t)
	const host = "192.0.2.1"
	var calls int
	k.finder.kind = func(string) string { return "lg" }
	k.finder.wakeWait = 25 * time.Millisecond
	k.finder.dlna = func(context.Context, string, int) (screen, error) {
		calls++
		return nil, dlna.ErrDiscoveryTimeout
	}
	k.finder.beam = func(context.Context, string, string, time.Duration, ...string) bool { return true }
	start := time.Now()
	if got, err := k.finder.find(t.Context(), tv{name: "living", host: host, via: "dlna"}, func(string) {}); got != nil || !errors.Is(err, dlna.ErrDiscoveryTimeout) {
		t.Fatalf("persistent missing renderer: %v, %v", got, err)
	}
	if calls != 2 || time.Since(start) > time.Second {
		t.Errorf("retry deadline: %d probes in %s", calls, time.Since(start))
	}
}

func TestPostWakeDeadlinePreservesSavedDiscoveryError(t *testing.T) {
	k := newTable(t)
	var calls int
	k.finder.kind = func(string) string { return "lg" }
	k.finder.wakeWait = 50 * time.Millisecond
	k.finder.settle = 0
	k.finder.dlna = func(ctx context.Context, _ string, _ int) (screen, error) {
		calls++
		if calls == 1 {
			return nil, dlna.ErrDiscoveryTimeout
		}
		<-ctx.Done()
		// The hostname lookup words its error for people, and keeps what caused it
		// (dlna's TestALookupCutShortIsStillTheDeadline)
		return nil, fmt.Errorf("can't find fixture.local: %w", ctx.Err())
	}
	k.finder.beam = func(context.Context, string, string, time.Duration, ...string) bool { return true }
	got, err := k.finder.find(t.Context(), tv{name: "living", host: "fixture.local", via: "dlna"}, func(string) {})
	if got != nil || !errors.Is(err, dlna.ErrDiscoveryTimeout) || calls != 2 {
		t.Errorf("discovery: %v, %v, probes %d", got, err, calls)
	}
}

// At the readiness deadline, an answer that isn't a timeout says more than the
// discovery timeout saved before it: a renderer that answered with a broken
// description, say (#625).
func TestPostWakeDeadlineKeepsANewerError(t *testing.T) {
	k := newTable(t)
	var calls int
	broken := errors.New("the TV's description isn't XML")
	k.finder.kind = func(string) string { return "lg" }
	k.finder.wakeWait = 50 * time.Millisecond
	k.finder.settle = 0
	k.finder.dlna = func(ctx context.Context, _ string, _ int) (screen, error) {
		calls++
		if calls == 1 {
			return nil, dlna.ErrDiscoveryTimeout
		}
		<-ctx.Done()
		return nil, broken
	}
	k.finder.beam = func(context.Context, string, string, time.Duration, ...string) bool { return true }
	got, err := k.finder.find(t.Context(), tv{name: "living", host: "192.0.2.1", via: "dlna"}, func(string) {})
	if got != nil || !errors.Is(err, broken) || calls != 2 {
		t.Errorf("discovery: %v, %v, probes %d", got, err, calls)
	}
}

// An accepted load is a third case: playback can start later, or fail
// to start within the existing deadline. Neither outcome calls for a
// second load on the same attempt while waiting for transport state.
func TestPostWakeCasterWaitsForPlaybackAfterAcceptedLoad(t *testing.T) {
	for _, plays := range []bool{true, false} {
		name := "late playback"
		if !plays {
			name = "playback timeout"
		}
		t.Run(name, func(t *testing.T) {
			k := newTable(t)
			const host = "192.0.2.1"
			tv := k.tvs[host]
			k.finder.kind = func(string) string { return "lg" }
			k.prep.kind = k.finder.kind
			k.do("play", on(host), k.film("postwake.mp4"))
			k.settle()
			k.is("starting", "Starting on the TV…")
			k.after(20 * time.Second)
			k.is("starting", "Starting on the TV…")
			if plays {
				tv.say = looked{state: "PLAYING"}
				k.after(time.Second)
				k.is("playing", "")
				k.told(tv, "load")
			} else {
				k.after(startWait + time.Second)
				k.is("error", "The TV didn't start playing. If it never fetched the video, run: rimokon firewall")
				k.told(tv, "load", "stop")
			}
			if len(k.runs) != 0 {
				t.Errorf("waiting for playback unexpectedly woke the TV: %q", k.runs)
			}
		})
	}
}
