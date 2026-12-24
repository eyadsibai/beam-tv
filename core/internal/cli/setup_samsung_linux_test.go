package cli

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	samsungsim "github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// A Samsung that has forgotten Beam's token asks again during setup's check; nobody answers,
// so setup says to run it again and how to bring the prompt back: the TV's Device List (#495).
// The token and the settings stay as they were.
func TestSetupOfASamsungWhosePromptTimesOut(t *testing.T) {
	tv, err := samsungsim.Start(samsungsim.Options{Pairing: "timeout"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	conf := "default = 'living'\n[tv.living]\nkind = 'samsung'\nhost = '" + tv.Host() + "'\nmac = '" + samsungsim.DefaultMAC + "'\n"
	setupBox(t, conf, discover.Device{IP: tv.Host(), Kind: "samsung", Name: "Hall"})
	token := pair.Path("samsung", "living", "token")
	if err := config.WritePrivate(token, []byte("10203040")); err != nil {
		t.Fatal(err)
	}
	code, _, errs, _ := runBeam(t, "setup", tv.Host())
	want := "Nobody answered the prompt on the TV.\nTry: accept the prompt on the TV. If none appears, remove Beam from the TV's Settings > General > External Device Manager > Device Connect Manager > Device List, then pair again. Deleting Rimokon's token doesn't clear that list.\n" +
		"rimokon: pairing prompt on Hall timed out; run rimokon setup again\n"
	if code != 1 || !strings.HasSuffix(errs, want) {
		t.Errorf("exit %d, stderr %q, want it to end %q", code, errs, want)
	}
	if got, _ := pair.Load(token); got != "10203040" {
		t.Errorf("the token is %q", got)
	}
	if got := configNow(t); got != conf {
		t.Errorf("the config is %q, want %q", got, conf)
	}
}
