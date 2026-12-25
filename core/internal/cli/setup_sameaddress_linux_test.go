package cli

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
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
			conf := "default = 'den'\n[tv.den]\nkind = 'samsung'\nhost = '" + tv.Host() + "'\n"
			if c.mac != "" {
				conf += "mac = '" + c.mac + "'\n"
			}
			setupBox(t, conf, discover.Device{IP: tv.Host(), Kind: "samsung", Name: "Hall"})
			code, out, errs, _ := runBeam(t, "setup")
			if code != 0 || !strings.Contains(errs, "setting up Hall ("+tv.Host()+") as "+c.as+"\n") ||
				strings.Contains(errs, otherTV) != (c.as != "den") {
				t.Errorf("exit %d\n%s\n%s", code, out, errs)
			}
			_, all := config.TVs(readTestSettings(t, configNow(t)))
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
			if s := readTestSettings(t, configNow(t)); s.Value("BEAM_TV") != c.as {
				t.Errorf("the current TV is %q", s.Value("BEAM_TV"))
			}
		})
	}
}

// A TV found isn't asked which it is by a line of another kind: an LG found where a Samsung is
// saved, with the Samsung's MAC, is the Samsung's line, though a Samsung there would give
// another MAC. (TestSavedAs's Samsung is at an address nobody answers, so it can't tell.)
func TestSavedAsNeverAsksALineOfAnotherKind(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no neighbour table: an LG doesn't say
	tv, err := samsung.Start(samsung.Options{MAC: "02:00:00:00:00:09"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	s := readTestSettings(t, "[tv.hall]\nkind = 'samsung'\nhost = '"+tv.Host()+"'\nmac = '02:00:00:00:00:31'\n")
	got, others := savedAs(t.Context(), s, discover.Device{IP: tv.Host(), Kind: "lg"}, nil)
	if got != "hall" || others != nil {
		t.Errorf("%q %q", got, others)
	}
	if n := tv.InfoAsks(); n != 0 {
		t.Errorf("the Samsung was asked for its device info %d times", n)
	}
}
