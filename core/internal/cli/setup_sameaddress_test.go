package cli

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// The router gives a saved TV's old address to another TV of the same kind (#252). It's told
// from the saved one by the MAC address it gives, the way its line saved it.

// otherTV is what setup says of a saved TV whose address another one has now.
const otherTV = "den was at this address, but this looks like another TV\n"

// machineIdentity is this computer's Android TV certificate, in the home: the one it pairs with.
func machineIdentity(t *testing.T) *x509.Certificate {
	t.Helper()
	cert, key, err := remotev2.MakeIdentity("Beam")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(config.KeysDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"androidtv-cert.pem": cert, "androidtv-key.pem": key} {
		if err := os.WriteFile(config.SecretFile(name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	block, _ := pem.Decode(cert)
	known, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return known
}

// An Android TV whose certificate names another MAC address than the one saved for the TV at
// its address isn't that TV: it's set up under a name of its own. It can't be paired here (no
// code is typed), so the settings are as they were; the saved TV's line most of all.
func TestSetupOfAnotherAndroidTVAtTheAddress(t *testing.T) {
	for _, c := range []struct {
		name, mac, as string
	}{
		{"another", "02:00:00:00:00:09", "androidtv"},
		{"the same", "02:00:00:00:00:41", "den"},
		{"the same, written another way", "02-00-00-00-00-41", "den"},
		{"one saved without its MAC", "", "den"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tv, err := atvremote.Start(atvremote.Options{Host: "127.0.0.1", MAC: "02:00:00:00:00:41"})
			if err != nil {
				t.Fatal(err)
			}
			defer tv.Close()
			conf := fmt.Sprintf("default = 'den'\n[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.1'\napi_port = %d\npair_port = %d\n", tv.APIPort(), tv.PairPort())
			if c.mac != "" {
				conf += "mac = '" + c.mac + "'\n"
			}
			setupBox(t, conf, discover.Device{IP: "127.0.0.1", Kind: "androidtv", Name: "TV"})
			machineIdentity(t)
			code, out, errs, _ := runBeam(t, "setup")
			says := "setting up TV (127.0.0.1) as " + c.as + "\n"
			if code != 1 || !strings.Contains(errs, says) || strings.Contains(errs, otherTV) != (c.as != "den") ||
				strings.Contains(out, "[set up as den]") != (c.as == "den") {
				t.Errorf("exit %d\n%s\n%s", code, out, errs)
			}
			if got := configNow(t); got != conf {
				t.Errorf("the config:\n%s", got)
			}
		})
	}
}

// beam discover names the TV saved at an address by the MAC address the TV there gives, where
// two are saved at it: the one that had it before and the one that has it now.
func TestDiscoverOfTwoTVsSavedAtAnAddress(t *testing.T) {
	tv, err := atvremote.Start(atvremote.Options{Host: "127.0.0.1", MAC: "02:00:00:00:00:41"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	ports := fmt.Sprintf("api_port = %d\npair_port = %d\n", tv.APIPort(), tv.PairPort())
	for _, c := range []struct {
		name, conf, as string
	}{
		{"the one there now second", "[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.1'\n%smac = '02:00:00:00:00:09'\n[tv.hall]\nkind = 'androidtv'\nhost = '127.0.0.1'\n%smac = '02:00:00:00:00:41'\n", "hall"},
		{"the one there now first", "[tv.hall]\nkind = 'androidtv'\nhost = '127.0.0.1'\n%smac = '02:00:00:00:00:41'\n[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.1'\n%smac = '02:00:00:00:00:09'\n", "hall"},
		{"neither", "[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.1'\n%smac = '02:00:00:00:00:09'\n[tv.hall]\nkind = 'androidtv'\nhost = '127.0.0.1'\n%smac = '02:00:00:00:00:08'\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			setupBox(t, fmt.Sprintf(c.conf, ports, ports), discover.Device{IP: "127.0.0.1", Kind: "androidtv", Name: "TV"})
			machineIdentity(t)
			for _, args := range [][]string{{"discover"}, {"discover", "--json"}} {
				code, out, errs, _ := runBeam(t, args...)
				for _, n := range []string{"den", "hall"} {
					if code != 0 || strings.Contains(out, n) != (n == c.as) {
						t.Errorf("%v: exit %d\n%s\n%s", args, code, out, errs)
					}
				}
			}
		})
	}
}

// Where the TV at an address doesn't say which it is, it's the one saved there of its kind, or
// else the first there: as before #252. A line of another kind is never asked.
func TestSavedAs(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no neighbour table: an LG doesn't say
	lg := discover.Device{IP: "192.0.2.9", Kind: "lg"}
	for _, c := range []struct {
		conf string
		d    discover.Device
		want string
	}{
		{"[tv.den]\nmac = '02:00:00:00:00:09'\nkind = 'lg'\nhost = '192.0.2.9'\n", lg, "den"},
		{"[tv.box]\nkind = 'dlna'\nhost = '192.0.2.9'\n[tv.den]\nkind = 'lg'\nhost = '192.0.2.9'\n", lg, "den"},
		{"[tv.box]\nkind = 'dlna'\nhost = '192.0.2.9'\n[tv.den]\nhost = '192.0.2.9'\n", lg, "den"},
		{"[tv.box]\nkind = 'dlna'\nhost = '192.0.2.9'\n", lg, "box"},
		{"[tv.hall]\nmac = '02:00:00:00:00:09'\nkind = 'samsung'\nhost = '192.0.2.9'\n", lg, "hall"},
		{"[tv.den]\nkind = 'lg'\nhost = '192.0.2.8'\n", lg, ""},
		{"", lg, ""},
	} {
		got, others := savedAs(t.Context(), readTestSettings(t, c.conf), c.d, nil)
		if got != c.want || others != nil {
			t.Errorf("%q: %q %q", c.conf, got, others)
		}
	}
}
