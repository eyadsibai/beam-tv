package device

import (
	"context"
	"fmt"
)

// VolumeKeys is an output that has only volume keys, for turning it up within a limit.
type VolumeKeys interface {
	// Volume is the level now, as the output says it itself.
	Volume(ctx context.Context) (Volume, error)
	// VolumeUp presses volume up once and returns the level the output said after it. It isn't
	// Known when the output didn't say one above from in time, and is from when it's as loud as it
	// goes.
	VolumeUp(ctx context.Context, from int) (Volume, error)
}

// volumeKeys gives use the output's keys, for as long as it runs.
type volumeKeys func(ctx context.Context, use func(context.Context, VolumeKeys) error) error

// firstPressRoom is how far below the limit the volume must be before the first press, as nobody
// has said yet how far one press goes. It's an assumption: a press that goes further is the last.
const firstPressRoom = 10

type exactVolumeKey struct{}

// ExactVolume is ctx for a change that must reach its level or not start (an app's startup
// volume): an output with only volume keys isn't turned up while a limit is in force.
func ExactVolume(ctx context.Context) context.Context {
	return context.WithValue(ctx, exactVolumeKey{}, true)
}

// ChangeVolumeByKeys is ChangeVolume for an output with only volume keys. While a limit is in
// force, it goes up one press at a time with keys, and never through send: reached is then the
// level it got to, and 0 when send was called.
func (target AudioTarget) ChangeVolumeByKeys(ctx context.Context, change VolumeChange, read volumeReader, keys volumeKeys, send func(VolumeChange, int, bool) error) (reached int, err error) {
	raise := func(ctx context.Context) error {
		return keys(ctx, func(ctx context.Context, k VolumeKeys) (err error) {
			reached, err = target.raise(ctx, change, k)
			return err
		})
	}
	if ctx.Value(exactVolumeKey{}) != nil {
		raise = nil
	}
	err = target.changeVolume(ctx, change, 0, read, raise, send, true)
	return reached, err
}

// raise presses volume up, once for each step or until the level is to, and reads the level after
// each press. Before each it needs room below the limit: firstPressRoom for the first, then two of
// the largest step seen. It ends quietly at the last level that's safe, or below to if one more
// press would pass it.
func (target AudioTarget) raise(ctx context.Context, change VolumeChange, keys VolumeKeys) (level int, err error) {
	cap, _, err := target.currentCap(ctx)
	if err != nil {
		return 0, err
	}
	level, err = knownLevel(ctx, keys.Volume, cap)
	if err != nil {
		return 0, err
	}
	to := min(change.To, 100)
	largest, room := 0, firstPressRoom
	for pressed := 0; ; pressed++ {
		if change.Step > 0 && pressed == change.Step || change.Step == 0 && (level >= to || pressed > 0 && level+largest > to) {
			return level, nil
		}
		cap, active, err := target.currentCap(ctx) // it may have ended or changed meanwhile
		if err != nil {
			return level, err
		}
		now := ""
		if active {
			now = fmt.Sprintf(" (volume limit is %d right now)", cap)
			switch {
			case level > cap || change.Step == 0 && to > cap:
				return level, capRefusal(cap)
			case level+room > cap && pressed == 0:
				return level, firstPressRefusal(cap, level)
			case level+room > cap:
				return level, nil
			}
		}
		vol, err := keys.VolumeUp(ctx, level)
		if ctx.Err() != nil {
			return level, ctx.Err()
		}
		if err != nil {
			return level, err
		}
		if vol.Known && vol.Level == level {
			return level, nil
		}
		if !vol.Known || vol.Level < level {
			return level, volumePolicyError("volume up was pressed, but no louder level was reported in time, so it isn't pressed again" + now)
		}
		moved := vol.Level - level
		if active && moved > room {
			return vol.Level, volumePolicyError(fmt.Sprintf("one press of volume up went from %d to %d, further than the %d allowed for, so it isn't pressed again", level, vol.Level, room) + now)
		}
		level, largest = vol.Level, max(largest, moved)
		room = 2 * largest
	}
}

func firstPressRefusal(cap, level int) error {
	return volumePolicyError(fmt.Sprintf("volume limit is %d right now, and the volume is %d; turning it up with a volume key needs at least %d below the limit", cap, level, firstPressRoom))
}
