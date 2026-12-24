package androidtv

import (
	"context"
	"net"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

func (s *session) AudioDestination() device.AudioTarget {
	var host string
	if s.r != nil {
		if addr := s.r.RemoteAddr(); addr != nil {
			host, _, _ = net.SplitHostPort(addr.String())
		}
	}
	return device.AudioTarget{LockHost: host, Output: "tv", Info: device.Info{Kind: "androidtv", Name: s.d.info.Name, Host: s.host}, Settings: s.audioSettings}
}

func (s *session) policyKey(ctx context.Context, code remotev2.KeyCode) error {
	target := s.AudioDestination()
	switch code {
	case remotev2.KeyVolumeUp, remotev2.KeyVolumeDown:
		step := 1
		if code == remotev2.KeyVolumeDown {
			step = -1
		}
		return target.ChangeVolume(ctx, device.VolumeChange{Step: step}, 0, s.policyVolume, func(device.VolumeChange, int, bool) error {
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
			if err := keypress.Go(ctx); err != nil {
				return err
			}
			return s.send(code)
		})
	case remotev2.KeyVolumeMute:
		return s.withMuteSession(ctx, func(ctx context.Context, current *session, hasQuietHours bool) error {
			return current.AudioDestination().ToggleMute(ctx, func(ctx context.Context) (device.Volume, bool, error) {
				vol, err := current.policyVolume(ctx)
				return vol, vol.Known, err
			}, func(on, explicit bool) error {
				if err := current.requireFreshMutePolicy(ctx, hasQuietHours); err != nil {
					return err
				}
				if hasQuietHours && !explicit {
					if err := current.AudioDestination().CheckUnmuteRetry(ctx, current.policyVolume); err != nil {
						return err
					}
				}
				return current.toggleMute(ctx, on, explicit)
			})
		})
	default:
		if err := keypress.Go(ctx); err != nil {
			return err
		}
		return s.send(code)
	}
}

// If a policy appeared after selecting an existing connection, do not trust
// its possibly stale report to choose a toggle direction.
func (s *session) requireFreshMutePolicy(ctx context.Context, fresh bool) error {
	if fresh {
		return nil
	}
	limited, err := s.AudioDestination().HasQuietHours(ctx)
	if err != nil {
		return err
	}
	if limited {
		return device.Wrap(device.ErrCantDo, "volume limits changed; try mute again", device.ErrVolumePolicy)
	}
	return nil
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
	target := s.AudioDestination()
	host := s.host
	if target.LockHost != "" {
		host = target.LockHost
	}
	return target.WithVolumePolicy(ctx, func(ctx context.Context) error {
		opened := keypress.Opening(ctx)
		fresh, err := s.d.openAt(ctx, host, connectWait)
		opened()
		if err != nil {
			return err
		}
		defer fresh.Close()
		fresh.audioSettings = s.audioSettings
		return run(ctx, fresh, true)
	})
}
