//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// castTV is what the cast journeys use of the runner, so that what they
// check can be tested against a fixture with its own clock as well as on
// the simulator.
type castTV interface {
	publicVideoTV
	castStatus(context.Context) (castSnapshot, error)
	now() time.Time
	pause(context.Context, time.Duration) error
}

func (r *runner) now() time.Time { return time.Now() }

func (r *runner) pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// pollCast asks for beam cast status --json every half second until
// condition holds, by the castTV's clock.
func pollCast(ctx context.Context, tv castTV, limit time.Duration, what string, condition func(castSnapshot) (bool, error)) (castSnapshot, error) {
	deadline := tv.now().Add(limit)
	var last castSnapshot
	for {
		status, err := tv.castStatus(ctx)
		if err != nil {
			return status, err
		}
		last = status
		ok, err := condition(status)
		if err != nil {
			return status, err
		}
		// What is seen only after the deadline is too late.
		if ok && !tv.now().After(deadline) {
			return status, nil
		}
		if !tv.now().Before(deadline) {
			return last, fmt.Errorf("timed out after %v waiting for %s (cast status: %s %q at %ds)", limit, what, last.State, last.Message, last.Position)
		}
		if err = tv.pause(ctx, 500*time.Millisecond); err != nil {
			return last, err
		}
	}
}

func waitPlaying(ctx context.Context, tv castTV, limit time.Duration) (castSnapshot, error) {
	return pollCast(ctx, tv, limit, "beam cast status: playing", func(s castSnapshot) (bool, error) {
		if s.State == "error" {
			return false, fmt.Errorf("the cast reported an error before playback: %q", s.Message)
		}
		return s.State == "playing", nil
	})
}

func stopCast(ctx context.Context, tv castTV) error {
	if _, err := tv.okWithin(ctx, 90*time.Second, "cast", "stop"); err != nil {
		return err
	}
	_, err := pollCast(ctx, tv, 30*time.Second, "cast stopped", func(s castSnapshot) (bool, error) {
		return s.State == "stopped" || s.State == "idle", nil
	})
	return err
}

// The clock checks allow 2 s each way, and 1 s more for cast status's whole seconds.
const castSlack = 3

// castRunOn is how long cast status goes on from where the TV last said it was, while the TV is
// slow to say again (the caster's runOn, #629).
const castRunOn = 5 * time.Second

// fileClockSpan is how long the file check watches cast status's clock: long enough that its
// run-on from a TV that has stopped answering can't pass for playing on, within castSlack.
const fileClockSpan = castRunOn + 2*castSlack*time.Second - time.Second

// followsTheClock checks that cast status's position moves with the
// clock while it plays: over a span, by the span, within castSlack.
func followsTheClock(ctx context.Context, tv castTV, span time.Duration) error {
	// The caster takes the TV's clock only once it has settled, 8 s after
	// a load: until then the position stands, then jumps.
	settling, err := tv.castStatus(ctx)
	if err != nil {
		return err
	}
	if _, err = pollCast(ctx, tv, 15*time.Second, "cast status's position to move", func(s castSnapshot) (bool, error) {
		return s.Position != settling.Position, nil
	}); err != nil {
		return fmt.Errorf("cast status's position stood at %ds while playing: %w", settling.Position, err)
	}
	first, err := tv.castStatus(ctx)
	if err != nil {
		return err
	}
	started := tv.now()
	if err = tv.pause(ctx, span); err != nil {
		return err
	}
	second, err := tv.castStatus(ctx)
	if err != nil {
		return err
	}
	elapsed := int(tv.now().Sub(started).Round(time.Second) / time.Second)
	moved := second.Position - first.Position
	if second.State != "playing" || moved < elapsed-castSlack || moved > elapsed+castSlack {
		return fmt.Errorf("cast status's position moved %ds in %ds of playing (%s at %ds)", moved, elapsed, second.State, second.Position)
	}
	return nil
}

// seekLandsWithin is how soon after beam seek returns cast status must
// play again.
const seekLandsWithin = 5 * time.Second

// seekLands runs beam seek, and checks the first cast status that plays
// after it, within seekLandsWithin. The caster shows the landing at once
// (0.10.0 on a real LG: +10 from 0:05 read 0:15 straight after): it takes
// the target as its position when the TV's seek returns, and holds it for
// graceSeek (4 s) while the TV plays on. So the reading must be from the
// target, less 1 s for whole seconds, to the target plus the time since the
// position was read before the seek, plus castSlack. The clock starts before
// that read, as the seek itself takes time (more on a slower TV). There's
// no waiting for a window that widens, into which a seek that didn't move
// would drift: such a +10 reads about 10 s short.
func seekLands(ctx context.Context, tv castTV, where string, target func(position int) int) error {
	before := tv.now()
	at, err := tv.castStatus(ctx)
	if err != nil {
		return err
	}
	to := target(at.Position)
	if _, err = tv.okWithin(ctx, 60*time.Second, "seek", where); err != nil {
		return err
	}
	returned := tv.now()
	for {
		s, err := tv.castStatus(ctx)
		if err != nil {
			return err
		}
		if s.State == "playing" {
			low, high := to-1, float64(to)+tv.now().Sub(before).Seconds()+castSlack
			if s.Position < low || float64(s.Position) > high {
				return fmt.Errorf("beam seek %s from %ds: cast status read %ds after it, not %d-%.0fs", where, at.Position, s.Position, low, high)
			}
			return nil
		}
		if tv.now().Sub(returned) >= seekLandsWithin {
			return fmt.Errorf("beam seek %s from %ds: cast status didn't play again within %v of it (%s %q)", where, at.Position, seekLandsWithin, s.State, s.Message)
		}
		if err = tv.pause(ctx, 500*time.Millisecond); err != nil {
			return err
		}
	}
}

// castFileChecks: the file plays, cast status's position follows the
// clock, beam seek 30, +10 and -5 land where they should, and beam cast
// stop brings back the app that was on before.
func castFileChecks(ctx context.Context, tv castTV, video, title string) error {
	before, err := tv.status(ctx)
	if err != nil {
		return err
	}
	if _, err = tv.okWithin(ctx, 120*time.Second, "cast", video); err != nil {
		return err
	}
	status, err := waitPlaying(ctx, tv, 60*time.Second)
	if err != nil {
		return err
	}
	if err = expect(len(status.Queue) > 0 && status.Queue[0].Src == video, "cast queue did not retain the local file"); err != nil {
		return err
	}
	if err = expect(title == "" || strings.Contains(status.Title, title), "cast status did not report the test clip title"); err != nil {
		return err
	}
	if err = followsTheClock(ctx, tv, fileClockSpan); err != nil {
		return err
	}
	for _, seek := range []struct {
		where  string
		target func(int) int
	}{
		{"30", func(int) int { return 30 }},
		{"+10", func(at int) int { return at + 10 }},
		{"-5", func(at int) int { return at - 5 }},
	} {
		if err = seekLands(ctx, tv, seek.where, seek.target); err != nil {
			return err
		}
	}
	if err = stopCast(ctx, tv); err != nil {
		return err
	}
	if err = tv.waitApp(ctx, 30*time.Second, before.App); err != nil {
		return fmt.Errorf("beam cast stop didn't bring back the app that was on before: %w", err)
	}
	return nil
}

// castToTheEnd: a short link plays, ends by itself (idle, "Finished"),
// and the app that was on before comes back.
func castToTheEnd(ctx context.Context, tv castTV, link string) error {
	before, err := tv.status(ctx)
	if err != nil {
		return err
	}
	if _, err = tv.okWithin(ctx, 120*time.Second, "cast", link); err != nil {
		return err
	}
	status, err := waitPlaying(ctx, tv, 120*time.Second)
	if err != nil {
		return err
	}
	if status.Duration <= 0 || status.Duration > 120 {
		return fmt.Errorf("cast status didn't give the short video's length (%ds)", status.Duration)
	}
	limit := time.Duration(status.Duration+60) * time.Second
	if _, err = pollCast(ctx, tv, limit, "the cast to finish by itself", func(s castSnapshot) (bool, error) {
		if s.State == "error" {
			return false, fmt.Errorf("the cast reported an error: %q", s.Message)
		}
		if s.State == "stopped" {
			return false, fmt.Errorf("the cast stopped before its end, at %ds of %ds (%q)", s.Position, status.Duration, s.Message)
		}
		return s.State == "idle" && s.Message == "Finished", nil
	}); err != nil {
		return err
	}
	if err = tv.waitApp(ctx, 60*time.Second, before.App); err != nil {
		return fmt.Errorf("the app that was on before didn't come back after the cast: %w", err)
	}
	return nil
}

// castAdvances: the cast plays, and cast status's position moves on while
// it does (#606: a converted 4K60 stream's position stood still).
func castAdvances(ctx context.Context, tv castTV, link string, span time.Duration) error {
	if _, err := tv.okWithin(ctx, 120*time.Second, "cast", link); err != nil {
		return err
	}
	status, err := waitPlaying(ctx, tv, 180*time.Second)
	if err != nil {
		return err
	}
	// A 4K60 link the TV can't take is converted: streamed, not played as it is.
	if status.Mode != "stream" {
		return fmt.Errorf("the 4K60 link wasn't converted: cast status says mode %q, not stream", status.Mode)
	}
	// The first seconds of a conversion may still be settling.
	if err := tv.pause(ctx, 5*time.Second); err != nil {
		return err
	}
	if err := followsTheClock(ctx, tv, span); err != nil {
		return err
	}
	return stopCast(ctx, tv)
}

// castAfterWake: the TV goes off, is woken, and a cast sent at once plays
// within 90 s of the wake (#606: the LG's DLNA renderer answers 30-40 s
// after it).
func castAfterWake(ctx context.Context, tv castTV, video string) error {
	if _, err := tv.okWithin(ctx, 90*time.Second, "off"); err != nil {
		return err
	}
	deadline := tv.now().Add(30 * time.Second)
	for {
		status, err := tv.status(ctx)
		if err == nil && !status.IsOn() {
			break
		}
		if !tv.now().Before(deadline) {
			return errors.New("the TV didn't turn off within 30s")
		}
		if err = tv.pause(ctx, time.Second); err != nil {
			return err
		}
	}
	if _, err := tv.okWithin(ctx, 90*time.Second, "on"); err != nil {
		return err
	}
	woken := tv.now()
	if _, err := tv.okWithin(ctx, 120*time.Second, "cast", video); err != nil {
		return err
	}
	if _, err := waitPlaying(ctx, tv, 90*time.Second-tv.now().Sub(woken)); err != nil {
		return fmt.Errorf("the cast sent right after the wake didn't play within 90s of it (#606): %w", err)
	}
	return stopCast(ctx, tv)
}

// castQueueMoves casts two files, then moves through the queue: next to
// the second, jump 1 back to the first, then next and at once prev (prev
// starts a video again instead, once it has played 10 s). After each of
// next, jump 1 and prev, cast status must follow the TV's clock, read each
// second for 12 s. v0.10.0 stood at 0:00 for about 8 s after a move
// (#606), so this is expected to fail there; it tries every move first.
func castQueueMoves(ctx context.Context, tv castTV, first, second string) error {
	before, err := tv.status(ctx)
	if err != nil {
		return err
	}
	if _, err = tv.okWithin(ctx, 120*time.Second, "cast", first, second); err != nil {
		return err
	}
	queued, err := waitVideo(ctx, tv, 0)
	if err != nil {
		return err
	}
	if err = expect(len(queued.Queue) == 2 && queued.Queue[0].Src == first && queued.Queue[1].Src == second,
		"cast queue did not keep both files, in order"); err != nil {
		return err
	}
	var lags []error
	for _, move := range []struct {
		words   []string
		to      int
		checked bool
	}{
		{[]string{"next"}, 1, true}, {[]string{"jump", "1"}, 0, true}, {[]string{"next"}, 1, false}, {[]string{"prev"}, 0, true},
	} {
		what := "after beam cast " + strings.Join(move.words, " ")
		if _, err = tv.okWithin(ctx, 60*time.Second, append([]string{"cast"}, move.words...)...); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		start, err := waitVideo(ctx, tv, move.to)
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		if !move.checked {
			continue
		}
		if err = followsAfterMove(ctx, tv, start, move.to); err != nil {
			if !errors.As(err, new(*lagError)) {
				return fmt.Errorf("%s: %w", what, err)
			}
			lags = append(lags, fmt.Errorf("%s: %w", what, err))
		}
	}
	if err = stopCast(ctx, tv); err != nil {
		return errors.Join(append(lags, err)...)
	}
	if err = tv.waitApp(ctx, 30*time.Second, before.App); err != nil {
		return errors.Join(append(lags, errors.New("beam cast stop didn't bring back the app that was on before"))...)
	}
	if len(lags) > 0 {
		return fmt.Errorf("%w\n(#606: cast status stands still for a while after a queue move)", errors.Join(lags...))
	}
	return nil
}

// waitVideo waits for cast status to play the queue's video at index.
func waitVideo(ctx context.Context, tv castTV, index int) (castSnapshot, error) {
	return pollCast(ctx, tv, 60*time.Second, fmt.Sprintf("video %d of the queue playing", index+1), func(s castSnapshot) (bool, error) {
		if s.State == "error" {
			return false, fmt.Errorf("the cast reported an error before playback: %q", s.Message)
		}
		return s.State == "playing" && s.Index == index, nil
	})
}

// lagError is cast status playing the right video, but not following the
// TV's clock.
type lagError struct {
	from int
	read []string
}

func (e *lagError) Error() string {
	return fmt.Sprintf("cast status didn't follow the TV's clock within 2 s: from %ds, it read %s", e.from, strings.Join(e.read, ", "))
}

// followFor is how long followsAfterMove reads cast status: 12 s on a real
// TV; the simulator tests shorten it.
var followFor = 12 * time.Second

// followsAfterMove reads cast status each second for followFor from start,
// when it first played the video: its position must stay within 2 s of
// start's plus the time since (and 1 s more for whole seconds).
func followsAfterMove(ctx context.Context, tv castTV, start castSnapshot, index int) error {
	began := tv.now()
	lag := &lagError{from: start.Position}
	off := false
	for second := 1; second <= int(followFor/time.Second); second++ {
		if wait := began.Add(time.Duration(second) * time.Second).Sub(tv.now()); wait > 0 {
			if err := tv.pause(ctx, wait); err != nil {
				return err
			}
		}
		s, err := tv.castStatus(ctx)
		if err != nil {
			return err
		}
		elapsed := tv.now().Sub(began).Seconds()
		if s.State != "playing" || s.Index != index {
			return fmt.Errorf("cast status left video %d after %.0fs: %s, video %d", index+1, elapsed, s.State, s.Index+1)
		}
		lag.read = append(lag.read, fmt.Sprintf("%ds at %.0fs", s.Position, elapsed))
		if drift := float64(s.Position) - (float64(start.Position) + elapsed); drift > castSlack || drift < -castSlack {
			off = true
		}
	}
	if off {
		return lag
	}
	return nil
}
