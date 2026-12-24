//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// castBroadcast casts a local clip as a broadcast to the one TV under test: it goes through the
// caster's broadcast, not its queue, whose TVs are followed by code of their own.
func castBroadcast(ctx context.Context, r *runner, _ io.Writer) (err error) {
	video, err := r.longVideo(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.castCleanup(ctx)) }()
	return castBroadcastChecks(ctx, r, r.selection.TV.Name, video)
}

// broadcastPause is how long the check leaves the broadcast paused: twice what the position may be off.
const broadcastPause = 2 * castSlack * time.Second

// castBroadcastChecks: cast --to plays on that TV alone, as the leader; cast status follows the clock,
// a seek and a resync land where they should, a pause holds the place and a resume goes on from it;
// cast stop brings back the app that was on before.
func castBroadcastChecks(ctx context.Context, tv castTV, name, video string) error {
	before, err := tv.status(ctx)
	if err != nil {
		return err
	}
	if _, err = tv.okWithin(ctx, 120*time.Second, "cast", video, "--to", name); err != nil {
		return err
	}
	s, err := waitPlaying(ctx, tv, 60*time.Second)
	if err != nil {
		return err
	}
	if len(s.Group) != 1 || s.Group[0].Name != name || s.Group[0].State != "playing" || s.Leader != name {
		return fmt.Errorf("cast status doesn't have this TV alone in the broadcast, playing and leading: %d in it, its own leader: %t", len(s.Group), s.Leader == name)
	}
	if err = followsTheClock(ctx, tv, fileClockSpan); err != nil {
		return err
	}
	if err = seekLands(ctx, tv, "30", func(int) int { return 30 }); err != nil {
		return err
	}
	if err = resyncStays(ctx, tv); err != nil {
		return err
	}
	if err = pauseHolds(ctx, tv); err != nil {
		return err
	}
	if err = stopCast(ctx, tv); err != nil {
		return err
	}
	if err = tv.waitApp(ctx, 30*time.Second, before.App); err != nil {
		return fmt.Errorf("cast stop didn't bring back the app that was on before the broadcast: %w", err)
	}
	return nil
}

// goesOn runs a cast command that may not move the video, and wants it in that state within limit, where
// it was: at most castSlack back, or on by the time that took and castSlack.
func goesOn(ctx context.Context, tv castTV, command, state string, limit time.Duration) (castSnapshot, error) {
	started := tv.now()
	at, err := tv.castStatus(ctx)
	if err != nil {
		return at, err
	}
	if _, err = tv.okWithin(ctx, 60*time.Second, "cast", command); err != nil {
		return at, err
	}
	s, err := pollCast(ctx, tv, limit, "the broadcast to be "+state, func(s castSnapshot) (bool, error) { return s.State == state, nil })
	if err != nil {
		return s, fmt.Errorf("after cast %s: %w", command, err)
	}
	low, high := at.Position-castSlack, float64(at.Position)+tv.now().Sub(started).Seconds()+castSlack
	if s.Position < low || float64(s.Position) > high {
		return s, fmt.Errorf("cast %s took it from %ds to %ds, not to %d-%.0fs", command, at.Position, s.Position, low, high)
	}
	return s, nil
}

// resyncStays: the only TV of a broadcast leads it, so a resync leaves it playing where it is.
func resyncStays(ctx context.Context, tv castTV) error {
	_, err := goesOn(ctx, tv, "resync", "playing", seekLandsWithin)
	return err
}

func pauseHolds(ctx context.Context, tv castTV) error {
	held, err := goesOn(ctx, tv, "pause", "paused", 5*time.Second)
	if err != nil {
		return err
	}
	if err = tv.pause(ctx, broadcastPause); err != nil {
		return err
	}
	s, err := tv.castStatus(ctx)
	if err != nil {
		return err
	}
	if off := s.Position - held.Position; s.State != "paused" || off < -castSlack || off > castSlack {
		return fmt.Errorf("the pause didn't hold: from %ds to %ds in %v (%s)", held.Position, s.Position, broadcastPause, s.State)
	}
	if _, err = goesOn(ctx, tv, "resume", "playing", 15*time.Second); err != nil {
		return err
	}
	return followsTheClock(ctx, tv, fileClockSpan)
}
