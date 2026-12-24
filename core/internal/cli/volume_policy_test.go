package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

type startupTV struct {
	bareTV
	t        *testing.T
	level    int
	mismatch bool
}

func (s *startupTV) Apps(context.Context) ([]device.App, error) {
	return []device.App{{ID: "netflix", Name: "Netflix"}}, nil
}
func (s *startupTV) AudioDestination() device.AudioTarget {
	return device.AudioTarget{Output: "tv", Info: device.Info{Kind: "lg", Name: "den", Host: "127.0.0.1"}}
}
func (s *startupTV) SetVolume(ctx context.Context, ch device.VolumeChange) error {
	return s.AudioDestination().ChangeVolume(ctx, ch, 1, nil, func(ch device.VolumeChange, _ int, _ bool) error { s.level = ch.To; return nil })
}
func (s *startupTV) Volume(context.Context) (device.Volume, error) {
	level := s.level
	if s.mismatch {
		level++
	}
	return device.Volume{Level: level, Known: true}, nil
}
func (s *startupTV) Launch(ctx context.Context, _ device.App, _ device.Params) error {
	if s.mismatch {
		s.t.Error("app launched despite an unconfirmed exact level")
	}
	if s.level != 20 {
		s.t.Errorf("startup level at launch: %d", s.level)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	unlock, err := config.LockState(canceled, s.AudioDestination().PolicyLockNames(ctx)[0])
	if err == nil {
		unlock()
		s.t.Error("other process could change the output between startup volume and launch")
	} else if !errors.Is(err, context.Canceled) {
		s.t.Errorf("lock check: %v", err)
	}
	return nil
}
func TestVolumePolicyAppHoldsLockThroughLaunch(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(`[tv.den]
kind="lg"
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
app_startup={netflix=20}
`), 0600); err != nil {
		t.Fatal(err)
	}
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	for _, mismatch := range []bool{false, true} {
		s := &startupTV{t: t, mismatch: mismatch}
		var out, stderr bytes.Buffer
		c := &command{beam: &beam{stdout: &out, stderr: &stderr, settings: settings}, drv: fakeDriver{s: s}}
		if code := c.app(context.Background(), []string{"netflix"}); (code != 0) != mismatch {
			t.Fatalf("launch mismatch=%t: %d %s", mismatch, code, stderr.String())
		}
	}
}
