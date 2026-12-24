package cli

import (
	"context"
	"fmt"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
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
	change := device.VolumeChange{To: level}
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
			if err := speaker.SetVolume(ctx, change); err != nil {
				return err
			}
			actual, err := speaker.Volume(ctx)
			if err != nil {
				return err
			}
			if !actual.Known || actual.Level != level {
				return device.Errorf(device.ErrCantDo, fmt.Sprintf("can't set app startup volume to %d; speaker did not confirm that level", level))
			}
			return launch(ctx)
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
		if leveler, ok := session.(device.Leveler); ok {
			actual, err := leveler.SetLevel(device.ExactVolume(ctx), level)
			if err != nil {
				return err
			}
			if actual != level {
				return device.Errorf(device.ErrCantDo, fmt.Sprintf("can't set app startup volume to %d; TV reached %d", level, actual))
			}
		} else {
			if err := session.SetVolume(device.ExactVolume(ctx), change); err != nil {
				return err
			}
			actual, err := session.Volume(ctx)
			if err != nil {
				return err
			}
			if !actual.Known || actual.Level != level {
				return device.Errorf(device.ErrCantDo, fmt.Sprintf("can't set app startup volume to %d; TV did not confirm that level", level))
			}
		}
		return launch(ctx)
	})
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
