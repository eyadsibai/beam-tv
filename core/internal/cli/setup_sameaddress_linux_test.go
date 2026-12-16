package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
	"github.com/eyadsibai/beam-tv/core/internal/sim/samsung"
)

// A Samsung whose device info gives another MAC address than the one saved for the TV at its
// address isn't that TV: it's set up under a name of its own, with its own MAC, and the saved
// TV's line stays as it was. (Linux: the simulated TV has an address of its own in 127/8, for
// the ports a Samsung has.)
func TestSetupOfAnotherSamsungAtTheAddress(t *testing.T) {
	for _, c := range []struct {
		name, mac, as string
	}{
		{"another", "02:00:00:00:00:09", "samsung"},
		{"the same", "02:00:00:00:00:31", "den"},
		{"one saved without its MAC", "", "den"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tv, err := samsung.Start(samsung.Options{MAC: "02:00:00:00:00:31", Name: "Hall"})
			if err != nil {
				t.Fatal(err)
			}
			defer tv.Close()
			den := "samsung " + tv.Host()
			if c.mac != "" {
				den += " mac=" + c.mac
			}
			setupBox(t, "BEAM_TV=den\nBEAM_TV_den='"+den+"'\n", discover.Device{IP: tv.Host(), Kind: "samsung", Name: "Hall"})
			code, out, errs, _, _ := runBeam(t, "setup")
			if code != 0 || !strings.Contains(errs, "setting up Hall ("+tv.Host()+") as "+c.as+"\n") ||
				strings.Contains(errs, otherTV) != (c.as != "den") {
				t.Errorf("exit %d\n%s\n%s", code, out, errs)
			}
			_, all := config.TVs(config.ParseSettings(configNow(t)))
			got := map[string]string{}
			for n, tv := range all {
				got[n] = config.FormatTV(tv)
			}
			want := map[string]string{"den": "samsung " + tv.Host() + " mac=02:00:00:00:00:31"}
			if c.as != "den" {
				want = map[string]string{"den": den, c.as: "samsung " + tv.Host() + " mac=02:00:00:00:00:31"}
			}
			if len(got) != len(want) || got["den"] != want["den"] || got[c.as] != want[c.as] {
				t.Errorf("the TVs saved: %q, not %q\n%s", got, want, configNow(t))
			}
			if s := config.ParseSettings(configNow(t)); s.Value("BEAM_TV") != c.as {
				t.Errorf("the current TV is %q", s.Value("BEAM_TV"))
			}
		})
	}
}

// A Samsung set up before that refuses this time (its key is gone, or empty) leaves its line,
// the TVs' order and the current one as they were. (From test_beam_setup.py's SamsungTV.)
func TestSetupOfASamsungSetUpBeforeThatRefuses(t *testing.T) {
	for _, token := range []*string{nil, new(string)} {
		tv, err := samsung.Start(samsung.Options{MAC: "02:00:00:00:00:31", Name: "TV Samsung Q60 Series (55)", Pairing: "deny"})
		if err != nil {
			t.Fatal(err)
		}
		defer tv.Close()
		old := "# mine\nBEAM_TV=box\nBEAM_TV_samsung='samsung " + tv.Host() + " mac=02:00:00:00:00:31 speaker=den'   # the den's\n" +
			"BEAM_TV_box='dlna 192.0.2.40'\n"
		setupBox(t, old, discover.Device{IP: tv.Host(), Kind: "samsung", Name: "TV Samsung Q60 Series (55)"})
		key := config.SecretFile("samsung.samsung-token")
		if token != nil {
			if err := os.MkdirAll(config.KeysDir(), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(key, []byte(*token), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		code, out, errs, _, _ := runBeam(t, "setup")
		if code != 1 || configNow(t) != old || !strings.Contains(out, "[set up as samsung]") {
			t.Errorf("token %v: exit %d\n%s\n%s\n%s", token != nil, code, out, errs, configNow(t))
		}
		data, err := os.ReadFile(key)
		if token == nil && !os.IsNotExist(err) || token != nil && (err != nil || string(data) != *token) {
			t.Errorf("token %v: the key is %q, %v", token != nil, data, err)
		}
	}
}
