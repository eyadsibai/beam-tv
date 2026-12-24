package cec

import (
	"context"
	"strconv"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

func (s *session) audioTarget() device.AudioTarget {
	info := s.d.info
	// All audio callers have opened and validated the adapter already.
	info.Host, _ = s.d.adapter()
	address, _ := s.d.tvAddress()
	return device.AudioTarget{Output: "tv", Info: info, Channel: strconv.Itoa(address), Settings: s.audioSettings}
}

func (s *session) policyPress(ctx context.Context, name string) error {
	send := func() error { return s.press(ctx, []string{name}) }
	code, _ := keyCode(name)
	switch code {
	case 0x41, 0x42, 0x43, 0x65, 0x66:
		// The adapter can already be held by a pipe/remote. Acquire it
		// before the volume lock in every path to avoid reverse ordering.
		if _, err := s.bus(ctx); err != nil {
			return err
		}
	}
	target := s.audioTarget()
	switch code {
	case 0x41, 0x42:
		step := 1
		if code == 0x42 {
			step = -1
		}
		read := s.Volume
		if _, named := audioKeys[keyName(name)]; !named {
			read = unknownTVVolume
		}
		_, err := target.ChangeVolumeByKeys(ctx, device.VolumeChange{Step: step}, read, s.volumeKeys, func(device.VolumeChange, int, bool) error {
			if err := target.CheckVolumeRetry(ctx, device.VolumeChange{Step: step}); err != nil {
				return err
			}
			return send()
		})
		return err
	case 0x43:
		if _, named := audioKeys[keyName(name)]; !named {
			// A raw code is sent to the TV, not the AVR. CEC cannot
			// establish the TV's own volume or the toggle direction.
			return target.MuteVolume(ctx, false, unknownTVVolume, func(_ int, _ bool) error { return send() })
		}
		return target.ToggleMute(ctx, func(ctx context.Context) (device.Volume, bool, error) {
			v, err := s.Volume(ctx)
			return v, err == nil && v.Known, err
		}, func(on, explicit bool) error {
			if explicit {
				return s.mute(ctx, on)
			}
			if err := target.CheckUnmuteRetry(ctx, s.Volume); err != nil {
				return err
			}
			return send()
		})
	case 0x65, 0x66:
		return target.MuteVolume(ctx, code == 0x65, unknownTVVolume, func(_ int, _ bool) error { return send() })
	default:
		return send()
	}
}

// volumeKeys gives use the audio system's keys, for turning it up within a limit.
func (s *session) volumeKeys(ctx context.Context, use func(context.Context, device.VolumeKeys) error) error {
	return use(ctx, volumeKeys{s})
}

type volumeKeys struct{ *session }

// VolumeUp asks for the level until two answers in a row are the same: an audio system may answer
// before it's done with the press.
func (k volumeKeys) VolumeUp(ctx context.Context, from int) (device.Volume, error) {
	b, err := k.bus(ctx)
	if err != nil {
		return device.Volume{}, err
	}
	if err := keypress.Go(ctx); err != nil {
		return device.Volume{}, err
	}
	end := time.Now().Add(reportWait)
	last, ok, err := b.volStep(ctx, true)
	for err == nil && ok {
		var now audio
		if now, ok, err = b.audio(ctx); err != nil || !ok {
			break
		}
		if time.Now().After(end) {
			return device.Volume{}, nil
		}
		if now.level > from && now.level == last.level {
			return device.Volume{Level: now.level, Known: true, Muted: now.muted}, nil
		}
		last = now
		select {
		case <-ctx.Done():
			return device.Volume{}, ctx.Err()
		case <-time.After(reportEvery):
		}
	}
	if err != nil {
		k.Close() // as press does: the next key opens the adapter again
	}
	return device.Volume{}, err
}

// How long the audio system has to say its level after a press within a limit, and how long that is
// left to settle before it's asked again.
const (
	reportWait  = 2 * time.Second
	reportEvery = 100 * time.Millisecond
)

func unknownTVVolume(context.Context) (device.Volume, error) {
	return device.Volume{}, nil
}
