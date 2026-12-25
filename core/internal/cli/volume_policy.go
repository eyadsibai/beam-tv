package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// appWithStartupVolume keeps setting and confirming the startup level and
// launching the app under the lock for the output actually being adjusted.
func (c *command) appWithStartupVolume(ctx context.Context, session device.Session, app device.App, launch func(context.Context) error) error {
	if c.settings == nil || !c.settings.VolumeLimits().HasStartup(app.ID) {
		return launch(ctx)
	}
	target, err := c.startupTVTarget(ctx, session)
	if err != nil {
		return err
	}
	level, name, found, err := target.AppStartup(ctx, c.settings, app.ID)
	if err != nil {
		return err
	}
	if !found {
		return launch(ctx)
	}
	if name != "" {
		_, speakers := config.Speakers(c.settings)
		cfg, ok := speakerOf(speakers[name])
		if !ok {
			return device.Errorf(device.ErrCantDo, "can't set app startup volume: linked speaker isn't configured")
		}
		if cfg, err = follow.Speaker(ctx, cfg, true); err != nil {
			return err
		}
		speaker, err := device.OpenSpeaker(cfg)
		if err != nil {
			return err
		}
		target = device.AudioTarget{Output: "speaker", Info: speaker.Info(), Channel: cfg.Field("zone")}
		if locator, ok := speaker.(device.SpeakerAudioOutput); ok {
			target, speaker, err = locator.AudioOutput(ctx)
			if err != nil {
				return err
			}
		}
		return target.WithVolumePolicy(ctx, func(ctx context.Context) error {
			return c.launchAt(ctx, level, speaker.Volume, func(ctx context.Context, level int) (int, error) {
				if err := speaker.SetVolume(ctx, device.VolumeChange{To: level}); err != nil {
					return unknownLevel, err
				}
				actual, err := speaker.Volume(ctx)
				if err != nil {
					return unknownLevel, err
				}
				if !actual.Known {
					actual.Level = unknownLevel
				}
				if actual.Level != level {
					return actual.Level, device.Errorf(device.ErrCantDo, fmt.Sprintf("can't set app startup volume to %d; speaker did not confirm that level", level))
				}
				return level, nil
			}, launch)
		})
	}
	if session == nil {
		session, err = c.drv.Connect(ctx, device.PairIfNeeded)
		if err != nil {
			return err
		}
		defer session.Close()
		target, err = c.startupTVTarget(ctx, session)
		if err != nil {
			return err
		}
	}
	return target.WithVolumePolicy(ctx, func(ctx context.Context) error {
		return c.launchAt(ctx, level, session.Volume, func(ctx context.Context, level int) (int, error) {
			if leveler, ok := session.(device.Leveler); ok {
				actual, err := leveler.SetLevel(device.ExactVolume(ctx), level)
				if err != nil {
					return unknownLevel, err
				}
				if actual != level {
					return actual, device.Errorf(device.ErrCantDo, fmt.Sprintf("can't set app startup volume to %d; TV reached %d", level, actual))
				}
				return level, nil
			}
			if err := session.SetVolume(device.ExactVolume(ctx), device.VolumeChange{To: level}); err != nil {
				return unknownLevel, err
			}
			actual, err := session.Volume(ctx)
			if err != nil {
				return unknownLevel, err
			}
			if !actual.Known {
				actual.Level = unknownLevel
			}
			if actual.Level != level {
				return actual.Level, device.Errorf(device.ErrCantDo, fmt.Sprintf("can't set app startup volume to %d; TV did not confirm that level", level))
			}
			return level, nil
		}, launch)
	})
}

const unknownLevel = -1

// launchAt sets the volume an app starts with, and opens the app once set has confirmed it: set gives the
// level that was reached. When the app doesn't open, the volume that read gave before is put back, unless
// somebody has changed it meanwhile. That's a change like any other, so a limit that has begun by now
// refuses to turn it up. After no answer the app may be open, and its volume stays.
func (c *command) launchAt(ctx context.Context, level int, read func(context.Context) (device.Volume, error),
	set func(ctx context.Context, level int) (reached int, err error), launch func(context.Context) error) error {
	before, unread := read(ctx)
	reached, err := set(ctx, level)
	if err == nil {
		if err = launch(ctx); err == nil || errors.Is(err, device.ErrNoAnswer) {
			return err
		}
	}
	if ctx.Err() != nil || unread != nil || !before.Known || reached == unknownLevel || before.Level == reached {
		return err
	}
	if now, e := read(ctx); e != nil || !now.Known || now.Level != reached {
		return err
	}
	if _, e := set(ctx, before.Level); e != nil {
		fmt.Fprintf(c.stderr, "%s: the volume is still %d; it was %d before\n", naming.Command(), reached, before.Level)
	}
	return err
}

func (c *command) startupTVTarget(ctx context.Context, session device.Session) (device.AudioTarget, error) {
	target := device.AudioTarget{Output: "tv", Info: c.drv.Info()}
	if locator, ok := session.(interface{ AudioDestination() device.AudioTarget }); ok {
		return locator.AudioDestination(), nil
	}
	if locator, ok := c.drv.(device.Locator); ok {
		host, err := locator.Host(ctx)
		if err != nil {
			return target, err
		}
		target.Host = host
	}
	return target, nil
}

// A delegated soco-cli command can address a whole group, and a long-running
// command can cross a quiet-hour boundary. Keep delegation only for a proven
// read-only shape while any Sonos policy is configured.
func (b *beam) sonosDelegationAllowed(args []string) bool {
	if b.settings == nil {
		return true
	}
	_, speakers := config.Speakers(b.settings)
	restricted := false
	for name, speaker := range speakers {
		kind := speaker.Value("kind")
		if or(kind, config.DefaultSpeakerKind) == "sonos" && b.settings.VolumeLimits().HasQuietHours("speaker", name) {
			restricted = true
			break
		}
	}
	if !restricted {
		return true
	}
	// soco-cli 0.4.82's action_processor.py lists these as getters.
	// Reject command chaining and options that can change a read into a write.
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "list_queue", "lq", "queue", "q":
		if len(args) == 1 {
			return true
		}
		if len(args) == 2 {
			_, ok := signedNumber(args[1])
			return ok
		}
	case "list_playlists", "playlists", "lp", "list_favourites", "list_favorites", "list_favs", "lf",
		"vol", "v", "group_volume", "group_vol", "gv", "group_mute", "queue_length", "ql":
		return len(args) == 1
	}
	return false
}
