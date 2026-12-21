//go:build linux || darwin

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
	"github.com/eyadsibai/beam-tv/core/internal/shared/pair"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

func TestSetupOffersDeveloperModeRenewal(t *testing.T) {
	for _, tc := range []struct {
		name               string
		args               []string
		saved, valid, want bool
	}{
		{"no consent", nil, true, true, false},
		{"yes", []string{"--yes"}, true, true, true},
		{"no token", []string{"--yes"}, false, false, false},
		{"expired", []string{"--yes"}, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sim, err := lg.Start(lg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer sim.Close()
			const token = "testToken123"
			if tc.valid {
				if err := sim.Set(map[string]any{"devmode_token": token}); err != nil {
					t.Fatal(err)
				}
			}
			setupBox(t, "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '"+sim.Host()+"'\n",
				discover.Device{IP: sim.Host(), Name: "LG", Kind: "lg"})
			t.Setenv("LGTV_DEVMODE_URL", "http://"+sim.Host()+":1817")
			t.Setenv("LGTV_DEVMODE_TOKEN", "")
			file := pair.Path("lg", "living", "devmode-token")
			if tc.saved {
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(token+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			systemctl := filepath.Join(os.Getenv("PATH"), "systemctl")
			if err := os.WriteFile(systemctl, []byte(`#!/bin/sh
case "$2" in
is-enabled) echo disabled; exit 1;;
enable) printf '%s\n' "$*" > "$HOME/renewal-enabled";;
*) exit 99;;
esac
`), 0o700); err != nil {
				t.Fatal(err)
			}
			code, out, errs, _ := runBeam(t, append([]string{"setup"}, tc.args...)...)
			if code != 0 {
				t.Fatalf("setup exit %d: %s %s", code, out, errs)
			}
			data, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "renewal-enabled"))
			if tc.want {
				if err != nil || string(data) != "--user enable --now lgtv-devmode-renew.timer\n" {
					t.Errorf("timer wasn't enabled: %s %v", data, err)
				}
			} else if !os.IsNotExist(err) {
				t.Errorf("timer was enabled without a valid detection and consent: %s %v", data, err)
			}
			if got := strings.Contains(out, "renewal timer"); got != (tc.saved && tc.valid) {
				t.Errorf("unexpected offer presence %v: %s", got, out)
			}
		})
	}
}
