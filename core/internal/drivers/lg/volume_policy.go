package lg

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

func (s *session) AudioDestination() device.AudioTarget {
	host, _, _ := net.SplitHostPort(s.ConnectedEndpoint())
	return device.AudioTarget{
		LockHost:      host,
		Output:        "tv",
		Info:          device.Info{Kind: "lg", Name: s.tv.conf.name, Host: s.tv.host},
		Settings:      &s.tv.audioSettings,
		ConfirmedName: s.tv.conf.name != "" && s.tv.conf.mac != "" && override() == "" && s.tv.conf.host != s.tv.host,
	}
}

func (s *session) policyVolume(ctx context.Context) (device.Volume, error) {
	vol, _, err := s.volumeState(ctx, 15*time.Second)
	return vol, err
}

// policyKey is also used by the terminal remote and its live pointer pipe.
// While a cap is active, a volume-up key becomes a bounded absolute change.
func (s *session) policyKey(ctx context.Context, name string, flush func() error, send func() error) error {
	before := func() error {
		if flush != nil {
			return flush()
		}
		return nil
	}
	switch name {
	case "VOLUMEUP", "VOLUMEDOWN":
		step := 1
		if name == "VOLUMEDOWN" {
			step = -1
		}
		read := func(ctx context.Context) (device.Volume, error) {
			if err := before(); err != nil {
				return device.Volume{}, err
			}
			return s.policyVolume(ctx)
		}
		return s.AudioDestination().ChangeVolume(ctx, device.VolumeChange{Step: step}, 1, read, func(ch device.VolumeChange, _ int, active bool) error {
			if active {
				if err := before(); err != nil {
					return err
				}
				return s.setVolume(ctx, ch)
			}
			if limited, err := s.AudioDestination().HasQuietHours(ctx); err != nil {
				return err
			} else if limited {
				if err := before(); err != nil {
					return err
				}
			}
			if err := s.AudioDestination().CheckVolumeRetry(ctx, ch); err != nil {
				return err
			}
			return send()
		})
	case "MUTE":
		target := s.AudioDestination()
		limited, err := target.HasQuietHours(ctx)
		if err != nil {
			return err
		}
		var want string
		var n int64
		var reservation config.WantReservation
		if limited {
			want = s.muteIntentFile()
			reservation = config.ReserveWant(want)
		}
		return target.ToggleMute(ctx, func(ctx context.Context) (device.Volume, bool, error) {
			if err := before(); err != nil {
				return device.Volume{}, false, err
			}
			return s.volumeState(ctx, 15*time.Second)
		}, func(on, explicit bool) error {
			if explicit {
				// Record the authorized direction. Preserve a distinct
				// token for a reserved key request, so immediate mute
				// admission is still recognizable after sequence repair.
				action := "unmute"
				if on {
					action = "mute"
				}
				if want == "" {
					want = s.muteIntentFile()
					n = config.Want(want, action)
				} else {
					var admitted bool
					var err error
					n, admitted, err = admitMute(want, "toggle-"+action, reservation, limited && !on)
					if err != nil {
						return err
					}
					if !admitted {
						return nil
					}
				}
				return s.mute(ctx, on, want, n, limited && !on)
			}
			if limited {
				if err := before(); err != nil {
					return err
				}
			}
			if err := target.CheckUnmuteRetry(ctx, s.policyVolume); err != nil {
				return err
			}
			if want != "" {
				var admitted bool
				var err error
				n, admitted, err = admitMute(want, "toggle", reservation, limited)
				if err != nil {
					return err
				}
				if !admitted {
					return nil
				}
				newer, err := config.CheckAskedSince(want, n, limited)
				if errors.Is(err, config.ErrWantBusy) {
					return muteOrderBusy(err)
				}
				if newer {
					return nil
				}
			}
			if err := send(); err != nil {
				return err
			}
			if want != "" {
				config.Settled(want, n)
			}
			return nil
		})
	default:
		return send()
	}
}

// A code-19 refusal means no audio request was taken. Check the current
// policy again before a delayed retry, since a quiet window or the settings
// can change while the TV gets ready. And a key pressed on a remote may have waited
// too long by then.
func (s *session) recheckAudioPolicy(ctx context.Context, uri string, payload any) error {
	if err := keypress.Go(ctx); err != nil {
		return err
	}
	switch uri {
	case "ssap://audio/volumeUp":
		return s.AudioDestination().CheckVolumeRetry(ctx, device.VolumeChange{Step: 1})
	case "ssap://audio/setVolume":
		fields, _ := payload.(map[string]any)
		level, ok := fields["volume"].(int)
		if !ok {
			return device.Errorf(device.ErrCantDo, "invalid volume retry")
		}
		return s.AudioDestination().CheckVolumeRetry(ctx, device.VolumeChange{To: level})
	case "ssap://audio/setMute":
		fields, _ := payload.(map[string]any)
		on, ok := fields["mute"].(bool)
		if !ok {
			return device.Errorf(device.ErrCantDo, "invalid mute retry")
		}
		if !on {
			return s.AudioDestination().CheckUnmuteRetry(ctx, s.policyVolume)
		}
	}
	return nil
}
