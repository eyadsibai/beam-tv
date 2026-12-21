package androidtv

import (
	"os"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// Pairing a TV at the address another TV had leaves that one's MAC alone: a line that saved
// another MAC address than the TV paired gives is another TV, which the router gave the
// address to this one from (#252). A line without one may well be this TV, and gets it.
func TestTheMACLeavesAnotherTVAlone(t *testing.T) {
	sim, d := unpaired(t, nil)
	h := sim.Host()
	line := "api_port = " + d.fields["api_port"] + "\npair_port = " + d.fields["pair_port"] + "\n"
	conf := "default = 'living'\n[tv.den]\nkind = 'androidtv'\nhost = '" + h + "'\n" + line + "mac = '02:00:00:00:00:09'\n" +
		"[tv.living]\nkind = 'androidtv'\nhost = '" + h + "'\n" + line +
		"[tv.hall]\nkind = 'androidtv'\nhost = '" + h + "'\n" + line
	for _, address := range []string{h, ""} {
		if err := os.MkdirAll(config.ConfigDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config.ConfigFile(), []byte(conf), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BEAM_TV", "living")
		in, out := typing(sim, right)
		if _, err := d.PairWithCode(bg, address, in, out); err != nil {
			t.Fatal(err)
		}
		s, err := config.Settings()
		if err != nil {
			t.Fatal(err)
		}
		_, all := config.TVs(s)
		if all["den"].Value("mac") != "02:00:00:00:00:09" || all["living"].Value("mac") != sim.MAC() ||
			all["hall"].Value("mac") != sim.MAC() || s.Value("BEAM_TV") != "living" {
			b, _ := os.ReadFile(config.ConfigFile())
			t.Errorf("pair %q: %s", address, b)
		}
	}
}
