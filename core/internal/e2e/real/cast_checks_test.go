//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// castFixture is a TV and caster with a clock of its own, so the cast
// journeys' checks run in no time, and each way they can fail can be made.
type castFixture struct {
	clock    time.Time
	events   []string
	app      string
	on       bool
	state    string
	message  string
	src      string
	length   int
	base     int       // position when playback's clock last started
	since    time.Time // when it did
	frozen   bool      // the position stands still (#606's 4K60 stream)
	noSeek   bool      // beam seek doesn't move it
	ends     bool      // the video finishes by itself
	errorOut bool      // the cast fails before playing
	playIn   time.Duration
	castAt   time.Time
	onAt     time.Time
	stopApp  string // the app on screen after cast stop, if not the one before
}

func newCastFixture() *castFixture {
	return &castFixture{clock: time.Unix(1700000000, 0), app: "com.webos.app.livetv", on: true, state: "idle", length: 75}
}

func (f *castFixture) now() time.Time { return f.clock }
func (f *castFixture) pause(_ context.Context, d time.Duration) error {
	f.clock = f.clock.Add(d)
	return nil
}

func (f *castFixture) position() int {
	if f.state != "playing" || f.frozen {
		return f.base
	}
	return min(f.base+int(f.clock.Sub(f.since)/time.Second), f.length)
}

func (f *castFixture) castStatus(context.Context) (castSnapshot, error) {
	if f.state == "starting" && !f.clock.Before(f.castAt.Add(f.playIn)) {
		if f.errorOut {
			f.state, f.message = "error", "fixture TV didn't answer"
		} else {
			f.state, f.base, f.since = "playing", 0, f.clock
		}
	}
	if f.state == "playing" && f.ends && f.position() >= f.length {
		f.state, f.message, f.base = "idle", "Finished", 0
	}
	s := castSnapshot{State: f.state, Message: f.message, Position: f.position(), Title: "beam-e2e-long", Duration: f.length}
	if f.src != "" {
		s.Queue = append(s.Queue, struct {
			Src string `json:"src"`
		}{f.src})
	}
	return s, nil
}

func (f *castFixture) status(context.Context) (statusSnapshot, error) {
	if !f.on && !f.onAt.IsZero() && !f.clock.Before(f.onAt) {
		f.on = true
	}
	s := statusSnapshot{On: f.on}
	s.Reachable, s.App = f.on, f.app
	s.Power = "off"
	if f.on {
		s.Power = "Active"
	}
	return s, nil
}

func (f *castFixture) okWithin(_ context.Context, _ time.Duration, args ...string) (Result, error) {
	command := strings.Join(args, " ")
	f.events = append(f.events, command)
	switch {
	case command == "off":
		f.on = false
	case command == "on":
		f.onAt = f.clock.Add(10 * time.Second)
	case args[0] == "cast" && len(args) == 2 && args[1] == "stop":
		f.state, f.base = "stopped", 0
		if f.stopApp != "" {
			f.app = f.stopApp
		}
	case args[0] == "cast":
		f.state, f.src, f.castAt = "starting", args[1], f.clock
	case args[0] == "seek":
		if f.noSeek {
			break
		}
		at := f.position()
		var by int
		if _, err := fmt.Sscan(args[1], &by); err != nil {
			return Result{}, err
		}
		if strings.HasPrefix(args[1], "+") || strings.HasPrefix(args[1], "-") {
			at += by
		} else {
			at = by
		}
		f.base, f.since = at, f.clock
	}
	return Result{}, nil
}

func (f *castFixture) waitApp(_ context.Context, _ time.Duration, app string) error {
	if f.app != app {
		return errors.New("fixture: another app on screen")
	}
	return nil
}

func TestCastFileChecks(t *testing.T) {
	ctx := context.Background()
	f := newCastFixture()
	f.playIn = 2 * time.Second
	check(t, castFileChecks(ctx, f, "/scratch/Videos/beam-e2e-long.mp4", "beam-e2e-long"))
	same(t, f.events, []string{"cast /scratch/Videos/beam-e2e-long.mp4", "seek 30", "seek +10", "seek -5", "cast stop"})
	for _, tc := range []struct {
		name  string
		spoil func(*castFixture)
		want  string
	}{
		{"the position stands still", func(f *castFixture) { f.frozen = true }, "position stood at 0s"},
		{"seek doesn't move it", func(f *castFixture) { f.noSeek = true }, "beam seek 30"},
		{"the earlier app doesn't come back", func(f *castFixture) { f.stopApp = "com.webos.app.mediaplayer" }, "didn't bring back the app"},
		{"the cast fails", func(f *castFixture) { f.errorOut = true }, "error before playback"},
		{"it never plays", func(f *castFixture) { f.playIn = time.Hour }, "timed out after 1m0s waiting for beam cast status: playing"},
		{"another title", func(f *castFixture) {}, "title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCastFixture()
			tc.spoil(f)
			title := "beam-e2e-long"
			if tc.name == "another title" {
				title = "another-clip"
			}
			err := castFileChecks(ctx, f, "/scratch/Videos/beam-e2e-long.mp4", title)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a failure with %q", err, tc.want)
			}
		})
	}
}

func TestCastToTheEnd(t *testing.T) {
	ctx := context.Background()
	f := newCastFixture()
	f.length, f.ends = 19, true
	check(t, castToTheEnd(ctx, f, publicShortLink))
	same(t, f.events, []string{"cast " + publicShortLink})
	f = newCastFixture()
	f.length = 19 // it never ends by itself
	if err := castToTheEnd(ctx, f, publicShortLink); err == nil || !strings.Contains(err.Error(), "to finish by itself") {
		t.Fatalf("a cast that didn't end passed: %v", err)
	}
	// The DLNA player stays on screen after the end.
	f = newCastFixture()
	f.length, f.ends = 19, true
	f2 := &endsOnPlayer{f}
	if err := castToTheEnd(ctx, f2, publicShortLink); err == nil || !strings.Contains(err.Error(), "didn't come back") {
		t.Fatalf("the earlier app not coming back passed: %v", err)
	}
	f = newCastFixture()
	f.length = 0
	if err := castToTheEnd(ctx, f, publicShortLink); err == nil || !strings.Contains(err.Error(), "length") {
		t.Fatalf("a cast without a length passed: %v", err)
	}
}

// endsOnPlayer leaves the TV's media player on screen once the cast is over.
type endsOnPlayer struct{ *castFixture }

func (e *endsOnPlayer) castStatus(ctx context.Context) (castSnapshot, error) {
	s, err := e.castFixture.castStatus(ctx)
	if s.State == "idle" {
		e.app = "com.webos.app.mediaplayer"
	}
	return s, err
}

func TestCastAdvances(t *testing.T) {
	ctx := context.Background()
	f := newCastFixture()
	f.length = 314
	check(t, castAdvances(ctx, f, public4KLink, 15*time.Second))
	same(t, f.events, []string{"cast " + public4KLink, "cast stop"})
	f = newCastFixture()
	f.length, f.frozen = 314, true
	if err := castAdvances(ctx, f, public4KLink, 15*time.Second); err == nil || !strings.Contains(err.Error(), "position stood at") {
		t.Fatalf("a frozen 4K60 position passed: %v", err)
	}
}

func TestCastAfterWake(t *testing.T) {
	ctx := context.Background()
	f := newCastFixture()
	f.playIn = 30 * time.Second
	check(t, castAfterWake(ctx, f, "/scratch/Videos/beam-e2e-long.mp4"))
	same(t, f.events, []string{"off", "on", "cast /scratch/Videos/beam-e2e-long.mp4", "cast stop"})
	// v0.10.0: the renderer answers too late, and the cast gives up.
	f = newCastFixture()
	f.playIn, f.errorOut = 15*time.Second, true
	if err := castAfterWake(ctx, f, "/scratch/Videos/beam-e2e-long.mp4"); err == nil || !strings.Contains(err.Error(), "#606") {
		t.Fatalf("a cast that failed after the wake passed: %v", err)
	}
	f = newCastFixture()
	f.playIn = 100 * time.Second
	if err := castAfterWake(ctx, f, "/scratch/Videos/beam-e2e-long.mp4"); err == nil || !strings.Contains(err.Error(), "within 90s") {
		t.Fatalf("a cast that played 100 s after the wake passed: %v", err)
	}
}
