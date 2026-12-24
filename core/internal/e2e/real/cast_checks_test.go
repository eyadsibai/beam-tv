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
	queue    []string
	index    int
	moveLag  time.Duration // after a load, cast status stands this long (#606's item 4)
	noMove   bool          // cast next, prev and jump don't move the queue
	seekLag  time.Duration // beam seek starts the seek this long after it's run
	seekTook time.Duration // and the TV takes this long to do it, playing on from the target
	landOff  int           // the seek lands this far off its target
	seekHold time.Duration // after the seek, cast status holds its bare target this long (the caster's graceSeek)
	mode     string        // cast status's mode: stream for a conversion
	stopAt   int           // playback stops on the TV at this position (0: never)
	castTook time.Duration // beam cast takes this long to return
	heldAt   int
	heldTill time.Time
	hangsAt  int    // the TV's clock stops there and the TV stops answering: cast status runs on for castRunOn, then stands (#629)
	group    string // the TV that cast --to named, "" for none
	noLeader bool
	resyncTo int  // where a resync takes it, if not to where it is
	noPause  bool // cast pause says paused, and the video goes on
	pauseTo  int  // cast pause leaves it here, if not where it was
	resumeTo int  // and cast resume goes on from here
	pausedAt time.Time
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
	if f.clock.Before(f.heldTill) {
		return f.heldAt
	}
	if f.state != "playing" || f.frozen || f.clock.Before(f.since.Add(f.moveLag)) {
		return f.base
	}
	at := min(f.base+int(f.clock.Sub(f.since)/time.Second), f.length)
	if f.hangsAt > 0 {
		at = min(at, f.hangsAt+int(castRunOn/time.Second))
	}
	return at
}

func (f *castFixture) castStatus(context.Context) (castSnapshot, error) {
	if f.state == "starting" && !f.clock.Before(f.castAt.Add(f.playIn)) {
		if f.errorOut {
			f.state, f.message = "error", "fixture TV didn't answer"
		} else {
			f.state, f.base, f.since = "playing", 0, f.clock
		}
	}
	if f.state == "playing" && f.stopAt > 0 && f.position() >= f.stopAt {
		f.state, f.message, f.base = "stopped", "Stopped on the TV", 0
	}
	if f.state == "playing" && f.ends && f.position() >= f.length {
		f.state, f.message, f.base = "idle", "Finished", 0
	}
	s := castSnapshot{State: f.state, Message: f.message, Position: f.position(), Title: "beam-e2e-long", Duration: f.length}
	s.Mode = f.mode
	s.Index = f.index
	if f.group != "" {
		s.Group = append(s.Group, struct {
			Name  string `json:"name"`
			State string `json:"state"`
		}{f.group, f.state})
		if !f.noLeader {
			s.Leader = f.group
		}
	}
	if f.state == "paused" && f.noPause {
		s.Position += int(f.clock.Sub(f.pausedAt) / time.Second)
	}
	for _, src := range f.queue {
		s.Queue = append(s.Queue, struct {
			Src string `json:"src"`
		}{src})
	}
	if f.src != "" && f.queue == nil {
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
	case command == "cast next" || command == "cast prev" || command == "cast jump 1":
		to := map[string]int{"cast next": f.index + 1, "cast prev": f.index - 1, "cast jump 1": 0}[command]
		if command == "cast prev" && f.position() > 10 {
			f.base, f.since = 0, f.clock // prev starts a video again after its first 10 s
			break
		}
		if !f.noMove && to >= 0 && to < len(f.queue) {
			f.index, f.state, f.castAt = to, "starting", f.clock
		}
	case command == "cast resync":
		if f.resyncTo > 0 {
			f.base, f.since = f.resyncTo, f.clock
		}
	case command == "cast pause":
		f.base, f.state, f.pausedAt = f.position(), "paused", f.clock
		if f.pauseTo > 0 {
			f.base = f.pauseTo
		}
	case command == "cast resume":
		if f.resumeTo > 0 {
			f.base = f.resumeTo
		}
		f.state, f.since = "playing", f.clock
	case args[0] == "cast" && len(args) == 2 && f.castTook > 0:
		f.clock = f.clock.Add(f.castTook)
		f.state, f.src, f.castAt = "starting", args[1], f.clock
	case args[0] == "cast" && len(args) == 4 && args[2] == "--to":
		f.group, f.state, f.src, f.castAt = args[3], "starting", args[1], f.clock
	case args[0] == "cast" && len(args) > 2:
		f.queue, f.index = args[1:], 0
		f.state, f.src, f.castAt = "starting", args[1], f.clock
	case args[0] == "cast":
		f.state, f.src, f.castAt = "starting", args[1], f.clock
	case args[0] == "seek":
		if f.noSeek {
			break
		}
		f.clock = f.clock.Add(f.seekLag)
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
		f.base, f.since = at+f.landOff, f.clock
		f.clock = f.clock.Add(f.seekTook)
		f.heldAt, f.heldTill = at+f.landOff, f.clock.Add(f.seekHold)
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
		{"the TV hangs, and status runs on from its last answer", func(f *castFixture) { f.hangsAt = 1 }, "position moved 5s in 10s"},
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
	// A cast that stops on the TV before its end is no natural end, though the app comes back.
	f = newCastFixture()
	f.length, f.ends, f.stopAt = 19, true, 7
	if err := castToTheEnd(ctx, f, publicShortLink); err == nil || !strings.Contains(err.Error(), "stopped before its end") {
		t.Fatalf("a cast stopped early passed: %v", err)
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
	f.length, f.mode = 314, "stream"
	check(t, castAdvances(ctx, f, public4KLink, 15*time.Second))
	same(t, f.events, []string{"cast " + public4KLink, "cast stop"})
	// Played as it is, not converted.
	f = newCastFixture()
	f.length, f.mode = 314, "direct"
	if err := castAdvances(ctx, f, public4KLink, 15*time.Second); err == nil || !strings.Contains(err.Error(), "converted") {
		t.Fatalf("a 4K60 link played without conversion passed: %v", err)
	}
	f = newCastFixture()
	f.length, f.frozen, f.mode = 314, true, "stream"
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
	// beam cast itself returning after the 90 s: playing then is too late.
	f = newCastFixture()
	f.castTook = 100 * time.Second
	if err := castAfterWake(ctx, f, "/scratch/Videos/beam-e2e-long.mp4"); err == nil || !strings.Contains(err.Error(), "within 90s") {
		t.Fatalf("a cast that returned 100 s after the wake passed: %v", err)
	}
	f = newCastFixture()
	f.playIn = 100 * time.Second
	if err := castAfterWake(ctx, f, "/scratch/Videos/beam-e2e-long.mp4"); err == nil || !strings.Contains(err.Error(), "within 90s") {
		t.Fatalf("a cast that played 100 s after the wake passed: %v", err)
	}
}

func TestCastQueueMoves(t *testing.T) {
	ctx := context.Background()
	first, second := "/scratch/Videos/beam-e2e-long.mp4", "/scratch/Videos/beam-e2e-long-b.mp4"
	f := newCastFixture()
	f.playIn = 2 * time.Second
	check(t, castQueueMoves(ctx, f, first, second))
	same(t, f.events, []string{"cast " + first + " " + second, "cast next", "cast jump 1", "cast next", "cast prev", "cast stop"})
	// v0.10.0: cast status stands at 0:00 for 8 s after each move.
	f = newCastFixture()
	f.playIn, f.moveLag = 2*time.Second, 8*time.Second
	err := castQueueMoves(ctx, f, first, second)
	if err == nil {
		t.Fatal("cast status standing still after the queue moves passed")
	}
	for _, want := range []string{"after beam cast next", "after beam cast jump 1", "after beam cast prev", "0s at 3s", "#606"} {
		includes(t, err.Error(), want)
	}
	same(t, f.events[len(f.events)-1], "cast stop")
	for _, tc := range []struct {
		name  string
		spoil func(*castFixture)
		want  string
	}{
		{"the queue doesn't move", func(f *castFixture) { f.noMove = true }, "video 2 of the queue playing"},
		{"the earlier app doesn't come back", func(f *castFixture) { f.stopApp = "com.webos.app.mediaplayer" }, "didn't bring back the app"},
		{"the cast fails", func(f *castFixture) { f.errorOut = true }, "error before playback"},
		{"the position stands still", func(f *castFixture) { f.frozen = true }, "didn't follow the TV's clock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCastFixture()
			tc.spoil(f)
			err := castQueueMoves(ctx, f, first, second)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a failure with %q", err, tc.want)
			}
		})
	}
}

// A real LG's DLNA seek takes about 3 s, and beam seek starts it a moment
// after the position was read: seekLands must still find the landing, and
// still refuse a wrong one.
func TestSeekLandsAfterASlowSeek(t *testing.T) {
	ctx := context.Background()
	slow := func() *castFixture {
		f := newCastFixture()
		f.state, f.base, f.since = "playing", 5, f.clock
		f.seekLag, f.seekTook = time.Second, 3*time.Second
		return f
	}
	for _, seek := range []struct {
		where  string
		target func(int) int
	}{{"30", func(int) int { return 30 }}, {"+10", func(at int) int { return at + 10 }}, {"-5", func(at int) int { return at - 5 }}} {
		check(t, seekLands(ctx, slow(), seek.where, seek.target))
		f := slow()
		f.landOff = 15
		if err := seekLands(ctx, f, seek.where, seek.target); err == nil || !strings.Contains(err.Error(), "after it, not") {
			t.Fatalf("beam seek %s landing 15 s off passed: %v", seek.where, err)
		}
	}
}

// The caster shows a seek's landing at once (on 0.10.0's real LG, +10 from
// 0:05 read 0:15 straight after): a seek that doesn't move mustn't pass by
// drifting into a window that widens.
func TestSeekLandsAtOnce(t *testing.T) {
	ctx := context.Background()
	for _, slowness := range []time.Duration{0, time.Second} {
		f := newCastFixture()
		f.state, f.base, f.since = "playing", 5, f.clock
		f.noSeek, f.seekLag = true, slowness
		if err := seekLands(ctx, f, "+10", func(at int) int { return at + 10 }); err == nil {
			t.Fatalf("a +10 that didn't move passed (seek starting %v late)", slowness)
		}
	}
	// It may take a moment to say it plays again.
	f := newCastFixture()
	f.state, f.base, f.since = "playing", 5, f.clock
	starting := &startingAfterSeek{castFixture: f, reads: 2}
	check(t, seekLands(ctx, starting, "+10", func(at int) int { return at + 10 }))
	// But not more than 5 s.
	f = newCastFixture()
	f.state, f.base, f.since = "playing", 5, f.clock
	starting = &startingAfterSeek{castFixture: f, reads: 20}
	if err := seekLands(ctx, starting, "+10", func(at int) int { return at + 10 }); err == nil || !strings.Contains(err.Error(), "within 5s") {
		t.Fatalf("a seek still starting 10 s later passed: %v", err)
	}
}

// startingAfterSeek says starting for reads cast status reads after a seek.
type startingAfterSeek struct {
	*castFixture
	reads  int
	sought bool
}

func (s *startingAfterSeek) okWithin(ctx context.Context, limit time.Duration, args ...string) (Result, error) {
	s.sought = s.sought || args[0] == "seek"
	return s.castFixture.okWithin(ctx, limit, args...)
}

func (s *startingAfterSeek) castStatus(ctx context.Context) (castSnapshot, error) {
	status, err := s.castFixture.castStatus(ctx)
	if s.sought && s.reads > 0 {
		s.reads--
		status.State = "starting"
	}
	return status, err
}

// The caster takes a seek's target as its position once the TV's seek
// returns, and holds it for graceSeek (4 s): on a TV whose seek takes 3 s or
// more, the first reading is the bare target, behind target plus the time
// since. That passes; a +10 that doesn't move, and a landing 15 s off, don't.
func TestSeekLandsWhileTheCasterHoldsTheTarget(t *testing.T) {
	ctx := context.Background()
	held := func(took time.Duration) *castFixture {
		f := newCastFixture()
		f.state, f.base, f.since = "playing", 5, f.clock
		f.seekTook, f.seekHold = took, 4*time.Second
		return f
	}
	for _, took := range []time.Duration{3 * time.Second, 3500 * time.Millisecond, 4 * time.Second} {
		for _, seek := range []struct {
			where  string
			target func(int) int
		}{{"30", func(int) int { return 30 }}, {"+10", func(at int) int { return at + 10 }}, {"-5", func(at int) int { return at - 5 }}} {
			if err := seekLands(ctx, held(took), seek.where, seek.target); err != nil {
				t.Fatalf("a %v seek %s held at its target failed: %v", took, seek.where, err)
			}
			f := held(took)
			f.landOff = 15
			if err := seekLands(ctx, f, seek.where, seek.target); err == nil {
				t.Fatalf("a %v seek %s landing 15 s off passed", took, seek.where)
			}
		}
		f := held(took)
		f.noSeek = true
		if err := seekLands(ctx, f, "+10", func(at int) int { return at + 10 }); err == nil {
			t.Fatalf("a +10 that didn't move passed (%v)", took)
		}
	}
}

func TestCastBroadcastChecks(t *testing.T) {
	const video = "/scratch/Videos/beam-e2e-long.mp4"
	f := newCastFixture()
	f.playIn = 2 * time.Second
	check(t, castBroadcastChecks(context.Background(), f, "living", video))
	same(t, f.events, []string{"cast " + video + " --to living", "seek 30", "cast resync", "cast pause", "cast resume", "cast stop"})
	for _, tc := range []struct {
		name  string
		spoil func(*castFixture)
		want  string
	}{
		{"it never plays", func(f *castFixture) { f.playIn = time.Hour }, "waiting for beam cast status: playing"},
		{"nobody leads", func(f *castFixture) { f.noLeader = true }, "alone in the broadcast, playing and leading: 1 in it, its own leader: false"},
		{"the position stands still", func(f *castFixture) { f.frozen = true }, "position stood at 0s"},
		{"seek doesn't move it", func(f *castFixture) { f.noSeek = true }, "beam seek 30"},
		{"a resync moves the leader", func(f *castFixture) { f.resyncTo = 3 }, "cast resync took it from"},
		{"a pause doesn't hold", func(f *castFixture) { f.noPause = true }, "the pause didn't hold"},
		{"a pause starts it over", func(f *castFixture) { f.pauseTo = 1 }, "cast pause took it from"},
		{"a resume starts it over", func(f *castFixture) { f.resumeTo = 1 }, "cast resume took it from"},
		{"a resume skips ahead", func(f *castFixture) { f.resumeTo = 60 }, "cast resume took it from"},
		{"the earlier app doesn't come back", func(f *castFixture) { f.stopApp = "com.webos.app.mediaplayer" }, "didn't bring back the app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCastFixture()
			tc.spoil(f)
			if err := castBroadcastChecks(context.Background(), f, "living", video); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a failure with %q", err, tc.want)
			}
		})
	}
}
