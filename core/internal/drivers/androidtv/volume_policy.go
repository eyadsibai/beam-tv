package androidtv

import (
	"context"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/androidtv/remotev2"
)

func (s *session) AudioDestination() device.AudioTarget {
	return device.AudioTarget{Output: "tv", Info: device.Info{Kind: "androidtv", Name: s.d.info.Name, Host: s.host}}
}

func (s *session) policyKey(ctx context.Context, code remotev2.KeyCode) error {
	target := s.AudioDestination()
	switch code {
	case remotev2.KeyVolumeUp, remotev2.KeyVolumeDown:
		step := 1
		if code == remotev2.KeyVolumeDown {
			step = -1
		}
		return target.ChangeVolume(ctx, device.VolumeChange{Step: step}, 0, s.Volume, func(device.VolumeChange, int, bool) error {
			return s.send(code)
		})
	case remotev2.KeyVolumeMute:
		return target.ToggleMute(ctx, func(ctx context.Context) (device.Volume, bool, error) {
			vol, err := s.Volume(ctx)
			return vol, vol.Known, err
		}, func(on, explicit bool) error {
			return s.toggleMute(ctx, on, explicit)
		})
	default:
		return s.send(code)
	}
}
