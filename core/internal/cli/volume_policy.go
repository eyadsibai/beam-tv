package cli

import (
	"context"
	"fmt"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// appStartupVolume runs only for an explicit app launch, after the app and
// its actual TV have been resolved. A linked speaker is the sound output.
// Any refusal must reach the caller before Launch is invoked.
func (c *command) appStartupVolume(ctx context.Context, session device.Session, app device.App) error {
	if c.settings == nil || !c.settings.VolumeLimits().HasStartup(app.ID) {
		return nil
	}
	target := device.AudioTarget{Output: "tv", Info: c.drv.Info()}
	if locator, ok := session.(interface{ AudioDestination() device.AudioTarget }); ok {
		target = locator.AudioDestination()
	} else if locator, ok := c.drv.(device.Locator); ok {
		host, err := locator.Host(ctx)
		if err != nil {
			return err
		}
		target.Host = host
	}
	level, name, found, err := target.AppStartup(ctx, c.settings, app.ID)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	change := device.VolumeChange{To: level}
	if name != "" {
		_, speakers := config.Speakers(c.settings)
		cfg, ok := speakerOf(speakers[name])
		if !ok {
			return device.Errorf(device.ErrCantDo, "can't set app startup volume: linked speaker isn't configured")
		}
		speaker, err := device.OpenSpeaker(cfg)
		if err != nil {
			return err
		}
		return speaker.SetVolume(ctx, change)
	}
	if session == nil {
		var err error
		session, err = c.drv.Connect(ctx, device.PairIfNeeded)
		if err != nil {
			return err
		}
		defer session.Close()
	}
	if leveler, ok := session.(device.Leveler); ok {
		actual, err := leveler.SetLevel(ctx, level)
		if err != nil {
			return err
		}
		if actual != level {
			return device.Errorf(device.ErrCantDo, fmt.Sprintf("can't set app startup volume to %d; TV reached %d", level, actual))
		}
		return nil
	}
	return session.SetVolume(ctx, change)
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
		if speaker.Value("kind") == "sonos" && b.settings.VolumeLimits().HasQuietHours("speaker", name) {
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
