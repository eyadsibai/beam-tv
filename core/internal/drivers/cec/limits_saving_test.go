package cec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const denCaps = `[tv.den]
kind="cec"
host="auto"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`

// Ways a config.toml looks for a moment while an editor saves it.
var midSave = map[string]func() error{
	"missing": func() error { return os.Remove(config.ConfigFile()) },
	"empty":   func() error { return os.WriteFile(config.ConfigFile(), nil, 0o600) },
	"broken":  func() error { return os.WriteFile(config.ConfigFile(), []byte("[volume_limits"), 0o600) },
}

func limited(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(denCaps), 0o600); err != nil {
		t.Fatal(err)
	}
}

// savingBus has an audio system at 20, and then at 30, muted. read runs at its first read.
type savingBus struct {
	audioChangedBus
	read func()
}

func (b *savingBus) audio(ctx context.Context) (audio, bool, error) {
	if b.reads == 0 && b.read != nil {
		b.read()
	}
	return b.audioChangedBus.audio(ctx)
}

func (b *savingBus) volStep(context.Context, bool) (audio, bool, error) {
	b.effects++
	return audio{31, true}, true, nil
}

func open(t *testing.T, b bus) *session {
	t.Helper()
	s, err := driver("auto").Connect(t.Context(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	s.(*session).b = b
	return s.(*session)
}

// An open remote keeps its limits while the config is being saved (#752).
func TestAnOpenRemoteKeepsItsLimitsWhileTheConfigIsSaved(t *testing.T) {
	for how, save := range midSave {
		for name, ask := range map[string]func(context.Context, *session) error{
			"volume up": func(ctx context.Context, s *session) error { return s.Key(ctx, "VOLUMEUP") },
			"mute key":  func(ctx context.Context, s *session) error { return s.Key(ctx, "MUTE") },
			"unmute":    func(ctx context.Context, s *session) error { return s.Mute(ctx, false) },
			"level":     func(ctx context.Context, s *session) error { _, err := s.SetLevel(ctx, 31); return err },
		} {
			t.Run(how+", "+name, func(t *testing.T) {
				limited(t)
				b := &savingBus{audioChangedBus: audioChangedBus{second: audio{30, true}, present: true}}
				s := open(t, b)
				if err := save(); err != nil {
					t.Fatal(err)
				}
				if err := ask(t.Context(), s); !errors.Is(err, device.ErrVolumePolicy) || b.effects != 0 {
					t.Errorf("%v, effects=%d", err, b.effects)
				}
			})
		}
	}
}

// A single command's last look at the limits, just before it sends, goes by those it began with.
func TestOneCommandKeepsItsLimitsToTheEnd(t *testing.T) {
	for how, save := range midSave {
		for name, ask := range map[string]func(context.Context, *session) error{
			"mute key": func(ctx context.Context, s *session) error { return s.Key(ctx, "MUTE") },
			"unmute":   func(ctx context.Context, s *session) error { return s.Mute(ctx, false) },
		} {
			t.Run(how+", "+name, func(t *testing.T) {
				limited(t)
				b := &savingBus{audioChangedBus: audioChangedBus{second: audio{30, true}, present: true}, read: func() {
					if err := save(); err != nil {
						t.Error(err)
					}
				}}
				if err := ask(t.Context(), open(t, b)); !errors.Is(err, device.ErrVolumePolicy) || b.effects != 0 {
					t.Errorf("%v, effects=%d", err, b.effects)
				}
			})
		}
	}
}
