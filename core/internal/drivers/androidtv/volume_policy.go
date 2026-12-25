package androidtv

import (
	"context"
	"net"
	"time"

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
	return device.AudioTarget{LockHost: host, Output: "tv", Info: device.Info{Kind: "androidtv", Name: s.d.info.Name, Host: s.host},
		ConfirmedName: s.d.followed(s.host), Settings: s.audioSettings}
}

func (s *session) policyKey(ctx context.Context, code remotev2.KeyCode) error {
	target := s.AudioDestination()
	switch code {
	case remotev2.KeyVolumeUp, remotev2.KeyVolumeDown:
		step := 1
		if code == remotev2.KeyVolumeDown {
			step = -1
		}
		_, err := target.ChangeVolumeByKeys(ctx, device.VolumeChange{Step: step}, s.policyVolume, s.volumeKeys, func(device.VolumeChange, int, bool) error {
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
			return s.r.Link().Send(ctx, func() error { return s.send(code) })
		})
		return err
	case remotev2.KeyVolumeMute:
		return s.withFreshSession(ctx, func(ctx context.Context, current *session, hasQuietHours bool) error {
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
		return s.r.Link().Send(ctx, func() error { return s.send(code) })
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

// A separate, already-open Android connection can still have the old
// report after another Beam command has completed. Obtain a new report on
// the exact same target under the shared lock before trusting a mute toggle,
// or a level that's to go up within a limit.
func (s *session) withFreshSession(ctx context.Context, run func(context.Context, *session, bool) error) error {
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
		fresh, err := s.d.openTo(ctx, s.host, host, connectWait, 0)
		opened()
		if err != nil {
			return err
		}
		defer fresh.Close()
		fresh.audioSettings = s.audioSettings
		return run(ctx, fresh, true)
	})
}

// volumeKeys gives use the TV's keys, for turning it up within a limit, on a connection of their own.
func (s *session) volumeKeys(ctx context.Context, use func(context.Context, device.VolumeKeys) error) error {
	return s.withFreshSession(ctx, func(ctx context.Context, fresh *session, _ bool) error {
		return use(ctx, volumeKeys{fresh})
	})
}

type volumeKeys struct{ s *session }

func (k volumeKeys) Volume(ctx context.Context) (device.Volume, error) { return k.s.policyVolume(ctx) }

// How long the TV has to say its level after a press within a limit, and how long it then has to
// say nothing more: some say each level on the way to the new one.
var (
	reportWait  = time.Second
	reportQuiet = 100 * time.Millisecond
)

func (k volumeKeys) VolumeUp(ctx context.Context, from int) (device.Volume, error) {
	now := k.s.r.State()
	if v := now.Volume; v != nil && v.Level == from && v.Level >= v.Max {
		return device.Volume{Level: v.Level, Known: true, Muted: v.Muted}, nil
	}
	before := now.VolumeReports
	if err := k.s.r.Link().Send(ctx, func() error { return k.s.send(remotev2.KeyVolumeUp) }); err != nil {
		return device.Volume{}, err
	}
	end := time.Now().Add(reportWait)
	seen, since := before, time.Now()
	for time.Now().Before(end) {
		sleep(ctx, pollEvery)
		if ctx.Err() != nil {
			return device.Volume{}, ctx.Err()
		}
		st := k.s.r.State()
		if st.VolumeReports != seen {
			seen, since = st.VolumeReports, time.Now()
		}
		if seen != before && st.Volume.Level > from && time.Since(since) >= reportQuiet {
			k.s.pressed.Store(false) // the TV has taken it: closing needn't wait for that
			return device.Volume{Level: st.Volume.Level, Known: true, Muted: st.Volume.Muted}, nil
		}
	}
	return device.Volume{}, k.s.gone()
}
