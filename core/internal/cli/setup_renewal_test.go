//go:build linux || darwin

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestSetupOffersDeveloperModeRenewal(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		args                            []string
		saved, valid, want, speakerOnly bool
	}{
		{name: "no consent", saved: true, valid: true},
		{name: "yes", args: []string{"--yes"}, saved: true, valid: true, want: true},
		{name: "no token", args: []string{"--yes"}},
		{name: "expired", args: []string{"--yes"}, saved: true},
		{name: "only a speaker", args: []string{"--yes"}, saved: true, valid: true, speakerOnly: true},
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
			found := discover.Device{IP: sim.Host(), Name: "LG", Kind: "lg"}
			if tc.speakerOnly {
				found = discover.Device{IP: "127.0.0.3", Name: "Den", Kind: "heos"}
			}
			setupBox(t, "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '"+sim.Host()+"'\n", found)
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
			if got := strings.Contains(out, "renewal timer"); got != (tc.saved && tc.valid && !tc.speakerOnly) {
				t.Errorf("unexpected offer presence %v: %s", got, out)
			}
		})
	}
}
