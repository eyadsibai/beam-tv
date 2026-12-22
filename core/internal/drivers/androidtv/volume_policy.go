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
			if step > 0 {
				limited, err := target.HasQuietHours(ctx)
				if err != nil {
					return err
				}
				if limited {
					if err := target.CheckVolumeRetry(ctx, device.VolumeChange{Step: step}); err != nil {
						return err
					}
				}
			}
			return s.send(code)
		})
	case remotev2.KeyVolumeMute:
		return s.withMuteSession(ctx, func(ctx context.Context, current *session, hasQuietHours bool) error {
			return current.AudioDestination().ToggleMute(ctx, func(ctx context.Context) (device.Volume, bool, error) {
				vol, err := current.Volume(ctx)
				return vol, vol.Known, err
			}, func(on, explicit bool) error {
				if hasQuietHours && !explicit {
					if err := current.AudioDestination().CheckUnmuteRetry(ctx, current.Volume); err != nil {
						return err
					}
				}
				return current.toggleMute(ctx, on, explicit)
			})
		})
	default:
		return s.send(code)
	}
}

// A separate, already-open Android connection can still have the old mute
// report after another Beam command has completed. Obtain a new report on
// the exact same target under the shared lock before trusting a mute toggle.
func (s *session) withMuteSession(ctx context.Context, run func(context.Context, *session, bool) error) error {
	limited, err := s.AudioDestination().HasQuietHours(ctx)
	if err != nil {
		return err
	}
	if !limited {
		return run(ctx, s, false)
	}
	return device.WithVolumePolicy(ctx, func(ctx context.Context) error {
		fresh, err := s.d.openAt(ctx, s.host, connectWait)
		if err != nil {
			return err
		}
		defer fresh.Close()
		return run(ctx, fresh, true)
	})
}
