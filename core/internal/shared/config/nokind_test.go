package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A TV with an address and no kind is read as an LG, and one without either stays without.
func TestTVsWithoutAKind(t *testing.T) {
	s, err := parseTOML(ConfigFile(), "[tv.den]\nhost = '192.0.2.9'\n[tv.empty]\nmac = 'aa'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.8'\n")
	if err != nil {
		t.Fatal(err)
	}
	_, all := TVs(s)
	for name, want := range map[string]struct {
		kind  string
		taken bool
	}{"den": {"lg", true}, "empty": {"", false}, "box": {"dlna", false}} {
		if tv := all[name]; tv.Value("kind") != want.kind || tv.KindTaken() != want.taken {
			t.Errorf("%s: kind %q, taken for it %v; want %+v", name, tv.Value("kind"), tv.KindTaken(), want)
		}
	}
	den := all["den"].Copy()
	if den.Set("kind", "lg"); den.KindTaken() {
		t.Error("a kind given to the TV is still only taken")
	}
}

// Only what gives the TV a kind (setup, pairing) writes one: a new address, a MAC, a speaker or
// another field are saved without the kind it's taken for.
func TestSavingATVWithoutAKindDoesntAddIt(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("BEAM_TV", "")
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	const den = "default = 'den'\n[tv.den] # mine\nhost = '192.0.2.9'\n"
	const arc = "[speaker.arc]\nkind = 'sonos'\nhost = '192.0.2.7'\n"
	for name, c := range map[string]struct {
		save  func() error
		after string
	}{
		"a new address and its MAC": {func() error { return SaveTVConf("lg", "192.0.2.10", "aa") }, strings.Replace(den, ".9'\n", ".10'\nmac = 'aa'\n", 1)},
		"its MAC":                   {func() error { return SaveTVMAC("den", "lg", "192.0.2.9", "aa") }, den + "mac = 'aa'\n"},
		"a field":                   {func() error { return SetTVFields("lg", "den", "", Field{"adb", "1"}) }, den + "adb = true\n"},
		"a speaker":                 {func() error { return LinkSpeaker("den", "arc") }, den + "speaker = 'arc'\n"},
		"its Cast ID":               {func() error { return SetCast("den", "x1") }, den + "cast = 'x1'\n"},
		"set up again":              {func() error { return AddTV("den", "lg", "192.0.2.9") }, den + "kind = 'lg'\n"},
		"paired":                    {func() error { _, err := AdoptTV("lg", "192.0.2.9", "den"); return err }, den + "kind = 'lg'\n"},
	} {
		if err := os.WriteFile(ConfigFile(), []byte(den+arc), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := c.save(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if b, _ := os.ReadFile(ConfigFile()); string(b) != c.after+arc {
			t.Errorf("%s: the config is %q, want %q", name, b, c.after+arc)
		}
	}
}
