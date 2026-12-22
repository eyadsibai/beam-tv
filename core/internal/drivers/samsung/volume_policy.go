package samsung

import (
	"context"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/dlna"
)

func (s *session) audioTarget(host string) device.AudioTarget {
	return device.AudioTarget{Output: "tv", Info: device.Info{Kind: "samsung", Name: s.d.info.Name, Host: host}}
}

func (s *session) policyVolume(ctx context.Context) (device.Volume, error) {
	host, err := s.d.address()
	if err != nil {
		return device.Volume{}, err
	}
	vol, err := dlna.VolumeForPolicy(ctx, host)
	return vol, dlnaErr(err)
}

func (s *session) policyKey(ctx context.Context, code string, hold bool, send func() error) error {
	switch code {
	case "KEY_VOLUP", "KEY_VOLDOWN", "KEY_MUTE":
	default:
		return send()
	}
	host, err := s.d.address()
	if err != nil {
		return err
	}
	target := s.audioTarget(host)
	if code == "KEY_MUTE" {
		return target.ToggleMute(ctx, func(ctx context.Context) (device.Volume, bool, error) {
			vol, err := s.policyVolume(ctx)
			return vol, false, err // Samsung remote's mute state is unknown.
		}, func(_, _ bool) error { return send() })
	}
	step, points := 1, 1
	if hold {
		points = 0 // The TV decides held-key repeat; there is no safe upper bound.
	}
	if code == "KEY_VOLDOWN" {
		step = -1
	}
	return target.ChangeVolume(ctx, device.VolumeChange{Step: step}, points, s.policyVolume, func(ch device.VolumeChange, _ int, active bool) error {
		if active && ch.Step == 0 {
			return dlnaErr(s.d.setVolume(ctx, host, ch.To))
		}
		return send()
	})
}
