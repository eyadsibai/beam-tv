package roku

import (
	"context"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func (s *session) AudioDestination() device.AudioTarget {
	reached, _ := s.reached.Load().(string)
	return device.AudioTarget{LockHost: reached, Output: "tv", Info: device.Info{Kind: "roku", Name: s.d.cfg.Name, Host: s.host}, Settings: s.audioSettings}
}

// withinLimits sends key if no volume limit is in force, or if it can't make the TV louder. A
// Roku never says its level, and its mute key turns the sound on as well as off.
func (s *session) withinLimits(ctx context.Context, key string, send func() error) error {
	target := s.AudioDestination()
	step := func(device.VolumeChange, int, bool) error { return send() }
	switch key {
	case "VolumeUp":
		return target.ChangeVolume(ctx, device.VolumeChange{Step: 1}, 0, s.Volume, step)
	case "VolumeDown":
		return target.ChangeVolume(ctx, device.VolumeChange{Step: -1}, 0, s.Volume, step)
	case "VolumeMute":
		return target.ToggleMute(ctx, func(ctx context.Context) (device.Volume, bool, error) {
			vol, err := s.Volume(ctx)
			return vol, false, err
		}, func(bool, bool) error { return send() })
	}
	return send()
}

// mayHold refuses to hold volume up or mute when the TV has quiet hours, now or later: they could
// begin while the key is held.
func (s *session) mayHold(ctx context.Context, key string) error {
	if key != "VolumeUp" && key != "VolumeMute" {
		return nil
	}
	limited, err := s.AudioDestination().HasQuietHours(ctx)
	if err == nil && limited {
		err = device.Wrap(device.ErrCantDo, "volume limit: can't safely hold this key with quiet hours configured", device.ErrVolumePolicy)
	}
	return err
}
