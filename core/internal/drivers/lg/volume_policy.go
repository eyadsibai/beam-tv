package lg

import (
	"context"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

func (s *session) AudioDestination() device.AudioTarget {
	return device.AudioTarget{
		Output:        "tv",
		Info:          device.Info{Kind: "lg", Name: s.tv.conf.name, Host: s.tv.host},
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
			return send()
		})
	case "MUTE":
		return s.AudioDestination().ToggleMute(ctx, func(ctx context.Context) (device.Volume, bool, error) {
			if err := before(); err != nil {
				return device.Volume{}, false, err
			}
			return s.volumeState(ctx, 15*time.Second)
		}, func(on, explicit bool) error {
			if explicit {
				return s.mute(ctx, on)
			}
			return send()
		})
	default:
		return send()
	}
}

// A code-19 refusal means no audio request was taken. Check the current
// policy again before a delayed retry, since a quiet window or the settings
// can change while the TV gets ready.
func (s *session) recheckAudioPolicy(ctx context.Context, uri string, payload any) error {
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
