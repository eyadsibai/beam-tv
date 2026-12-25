package caster

import (
	"context"
	"errors"
	"time"
)

type moveReading struct {
	state string
	at    float64
	known bool
}

func moveReceiver(s screen) screen {
	if t, ok := s.(*inTurn); ok {
		return t.screen
	}
	return s
}

var errBusyTV = errors.New("the second TV is already in use or couldn't confirm it is idle")
var errNotOurs = errors.New("couldn't confirm the video on the TV; leaving it alone")

func freeForMove(ctx context.Context, s screen) error {
	switch d := moveReceiver(s).(type) {
	case *castScreen:
		if _, err := d.ask(sayWait, "idle_for_move"); err != nil {
			return errBusyTV
		}
		return nil
	case *dlnaScreen:
		return d.freeForMove(ctx)
	default:
		return errBusyTV
	}
}

func (s *dlnaScreen) freeForMove(ctx context.Context) error {
	switch s.p.State(ctx) {
	case "STOPPED", "NO_MEDIA_PRESENT":
		return nil
	}
	return errBusyTV
}

func readMove(ctx context.Context, s screen, uri string) (moveReading, error) {
	if uri == "" || ctx.Err() != nil {
		return moveReading{}, errNotOurs
	}
	switch d := moveReceiver(s).(type) {
	case *castScreen:
		result, err := d.ask(sayWait, "move_status", "url", uri)
		if err != nil || result == nil {
			return moveReading{}, errNotOurs
		}
		return moveReading{text(result.Get("state")), number(result.Get("position")), result.Get("known") == true}, nil
	case *dlnaScreen:
		state := d.p.State(ctx)
		at, known, _ := d.p.Position(ctx)
		if got, err := d.p.MediaURI(ctx); err != nil || got != uri {
			return moveReading{}, errNotOurs
		}
		return moveReading{state, float64(at), known && at >= 0}, nil
	}
	return moveReading{}, errNotOurs
}

// A seek must address the same load as the clock that called for it.
func alignMove(ctx context.Context, s screen, uri string, at float64) error {
	if at < 0 || ctx.Err() != nil {
		return errNotOurs
	}
	switch d := moveReceiver(s).(type) {
	case *castScreen:
		_, err := d.ask(sayWait, "move_seek", "url", uri, "t", seconds(at))
		return err
	case *dlnaScreen:
		if got, e := d.p.MediaURI(ctx); e == nil && got == uri {
			return d.p.Seek(ctx, int64(at))
		}
	}
	return errNotOurs
}

// A commit may stop only a still-playing source. Rollback can also
// reclaim the exact load that's starting, or that someone paused.
func stopExact(ctx context.Context, s screen, uri, phase string) error {
	if ctx.Err() != nil || uri == "" {
		return errNotOurs
	}
	switch d := moveReceiver(s).(type) {
	case *castScreen:
		_, err := d.ask(2*sayWait, "move_stop", "url", uri, "phase", phase)
		return err
	case *dlnaScreen:
		state := d.p.State(ctx)
		if state != "PLAYING" && !(phase == "discard" && (loading(state) || state == "PAUSED_PLAYBACK" || state == "STOPPED")) {
			return errNotOurs
		}

		until, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if ctx.Err() != nil {
			return errNotOurs
		}

		if got, e := d.p.MediaURI(until); e != nil || got != uri {
			return errNotOurs
		}
		if err := d.p.Stop(until); err != nil {
			return errors.New("the TV did not acknowledge stop")
		}
		for {
			switch d.p.State(until) {
			case "STOPPED", "NO_MEDIA_PRESENT":
				return nil
			}
			if !pause(until, 100*time.Millisecond) {
				return errors.New("the TV didn't confirm it stopped")
			}
		}
	}
	return errNotOurs
}
