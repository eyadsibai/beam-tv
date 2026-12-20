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
		if err != nil || ok {
			return status, err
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

// seekLands runs beam seek and checks where cast status says it is: at
// target, plus the time since the seek, within castSlack.
func seekLands(ctx context.Context, tv castTV, where string, target func(position int) int) error {
	at, err := tv.castStatus(ctx)
	if err != nil {
		return err
	}
	want := target(at.Position)
	if _, err = tv.okWithin(ctx, 60*time.Second, "seek", where); err != nil {
		return err
	}
	sought := tv.now()
	_, err = pollCast(ctx, tv, 20*time.Second, "beam seek "+where+" to land", func(s castSnapshot) (bool, error) {
		since := int(tv.now().Sub(sought) / time.Second)
		return s.State == "playing" && s.Position >= want-castSlack && s.Position <= want+since+castSlack, nil
	})
	if err != nil {
		return fmt.Errorf("beam seek %s from %ds, to %ds: %w", where, at.Position, want, err)
	}
	return nil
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
	if err = followsTheClock(ctx, tv, 5*time.Second); err != nil {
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
		return s.State == "idle" || s.State == "stopped", nil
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
	if _, err := waitPlaying(ctx, tv, 180*time.Second); err != nil {
		return err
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
