package device

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// Ways a config.toml looks for a moment while an editor saves it.
var midSave = map[string]func() error{
	"missing": func() error { return os.Remove(config.ConfigFile()) },
	"empty":   func() error { return os.WriteFile(config.ConfigFile(), nil, 0o600) },
	"a line":  func() error { return os.WriteFile(config.ConfigFile(), []byte("\n"), 0o600) },
	"broken":  func() error { return os.WriteFile(config.ConfigFile(), []byte("[volume_limits"), 0o600) },
}

func write(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(config.ConfigFile(), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// louder are the requests that a limit of 25 refuses at a level of 26. between runs after the
// first look at the limits, as the level is asked for.
func louder(target AudioTarget, between func()) map[string]func(ctx context.Context) (sent bool, err error) {
	read := func(context.Context) (Volume, error) {
		between()
		return Volume{Level: 26, Known: true, Muted: true}, nil
	}
	return map[string]func(context.Context) (bool, error){
		"up": func(ctx context.Context) (sent bool, err error) {
			err = target.ChangeVolume(ctx, VolumeChange{Step: 1}, 1, read, func(VolumeChange, int, bool) error { sent = true; return nil })
			return
		},
		"unmute": func(ctx context.Context) (sent bool, err error) {
			err = target.MuteVolume(ctx, false, read, func(int, bool) error { sent = true; return nil })
			return
		},
		"toggle": func(ctx context.Context) (sent bool, err error) {
			err = target.ToggleMute(ctx, func(ctx context.Context) (Volume, bool, error) { v, err := read(ctx); return v, true, err },
				func(bool, bool) error { sent = true; return nil })
			return
		},
	}
}

// An open connection keeps its limits while the config is being saved (#752), warns once, and
// goes by the file again as soon as it's back.
func TestLimitsStayWhileTheConfigIsSaved(t *testing.T) {
	for how, save := range midSave {
		t.Run(how, func(t *testing.T) {
			volumePolicyHome(t, caps)
			var warned strings.Builder
			open := &AudioPolicySettings{}
			open.WarnOnInvalidConfig(&warned, "pipe")
			open.Prime()
			target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}, Settings: open}
			if err := save(); err != nil {
				t.Fatal(err)
			}
			for name, ask := range louder(target, func() {}) {
				if sent, err := ask(t.Context()); sent || !errors.Is(err, ErrVolumePolicy) {
					t.Errorf("%s: sent %v, %v", name, sent, err)
				}
			}
			if quiet, err := target.HasQuietHours(t.Context()); !quiet || err != nil {
				t.Errorf("quiet hours: %v, %v", quiet, err)
			}
			if got := warned.String(); got != "pipe: config.toml could not be read; using last valid volume settings\n" {
				t.Errorf("warned %q", got)
			}
			write(t, strings.ReplaceAll(caps, "max=25", "max=40"))
			if sent, err := louder(target, func() {})["up"](t.Context()); !sent || err != nil {
				t.Errorf("the saved file doesn't count: sent %v, %v", sent, err)
			}
			write(t, "default = 'den'\n")
			if quiet, err := target.HasQuietHours(t.Context()); quiet || err != nil {
				t.Errorf("limits that were taken out stay: %v, %v", quiet, err)
			}
		})
	}
}

// One command keeps the limits it began with, whatever the file looks like by the time it sends.
func TestOneCommandKeepsItsLimits(t *testing.T) {
	for how, save := range midSave {
		for name := range louder(AudioTarget{}, nil) {
			t.Run(how+", "+name, func(t *testing.T) {
				volumePolicyHome(t, caps)
				target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}
				ask := louder(target, func() {
					if err := save(); err != nil {
						t.Error(err)
					}
				})[name]
				if sent, err := ask(t.Context()); sent || !errors.Is(err, ErrVolumePolicy) {
					t.Errorf("sent %v, %v", sent, err)
				}
			})
		}
	}
}

// Without a config there are no limits: for a command that starts then, though another in the same
// program had some, and for a connection opened then, until there's a config.
func TestNoConfigIsNoLimits(t *testing.T) {
	for _, how := range []string{"missing", "empty", "a line"} {
		t.Run(how, func(t *testing.T) {
			volumePolicyHome(t, caps)
			target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}
			up := louder(target, func() {})["up"]
			if sent, _ := up(t.Context()); sent {
				t.Fatal("no limit to begin with")
			}
			if err := midSave[how](); err != nil {
				t.Fatal(err)
			}
			if sent, err := up(t.Context()); !sent || err != nil {
				t.Errorf("a new command: sent %v, %v", sent, err)
			}
			var warned strings.Builder
			target.Settings = &AudioPolicySettings{}
			target.Settings.WarnOnInvalidConfig(&warned, "pipe")
			target.Settings.Prime()
			up = louder(target, func() {})["up"]
			if sent, err := up(t.Context()); !sent || err != nil || warned.Len() != 0 {
				t.Errorf("a new connection: sent %v, %v, warned %q", sent, err, warned.String())
			}
			write(t, caps)
			if sent, err := up(t.Context()); sent || !errors.Is(err, ErrVolumePolicy) {
				t.Errorf("limits set later: sent %v, %v", sent, err)
			}
		})
	}
}

// The locks taken before one that can't be had are let go, or an open remote would keep other
// commands waiting until it closes.
func TestLocksAreLetGoWhenALaterOneIsBusy(t *testing.T) {
	volumePolicyHome(t, caps)
	target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "localhost"}}
	names := target.PolicyLockNames(t.Context())
	if len(names) < 2 {
		t.Fatalf("one lock only: %q", names)
	}
	last := names[len(names)-1]
	busy, err := config.LockState(t.Context(), last)
	if err != nil {
		t.Fatal(err)
	}
	defer busy()
	refused := target.WithVolumePolicy(t.Context(), func(context.Context) error { t.Error("ran without its locks"); return nil })
	if !errors.Is(refused, ErrVolumePolicy) {
		t.Fatalf("%v", refused)
	}
	ran := false
	if err := target.ChangeVolume(t.Context(), VolumeChange{Step: -1}, 1, nil, func(VolumeChange, int, bool) error {
		ran = true
		free(t, names[:len(names)-1]) // already before the change is sent without them
		return nil
	}); err != nil || !ran {
		t.Errorf("a step down: sent %v, %v", ran, err)
	}
	free(t, names[:len(names)-1])
}

// free fails t for each lock that something has.
func free(t *testing.T, names []string) {
	t.Helper()
	for _, name := range names {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		unlock, err := config.LockState(ctx, name)
		cancel()
		if err != nil {
			t.Errorf("%s is still held: %v", name, err)
			continue
		}
		unlock()
	}
}

// HDMI-CEC's auto may be any adapter, so it shares a lock with each: the limits treat them as one.
func TestCECAdaptersShareALock(t *testing.T) {
	volumePolicyHome(t, caps)
	path := filepath.Join(t.TempDir(), "cec0")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	on := func(host, channel string) []string {
		return AudioTarget{Output: "tv", Info: Info{Kind: "cec", Host: host}, Channel: channel}.PolicyLockNames(t.Context())
	}
	for _, auto := range []string{"auto", ""} {
		t.Run("host "+auto, func(t *testing.T) {
			for _, name := range on(auto, "0") {
				unlock, err := config.LockState(t.Context(), name)
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
			}
			target := AudioTarget{Output: "tv", Info: Info{Kind: "cec", Host: path}, Channel: "5"}
			if err := target.WithVolumePolicy(t.Context(), func(context.Context) error { return nil }); !errors.Is(err, ErrVolumePolicy) {
				t.Errorf("both at once: %v", err)
			}
		})
	}
}
