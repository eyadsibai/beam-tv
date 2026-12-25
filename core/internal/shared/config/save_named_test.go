package config

import (
	"os"
	"path/filepath"
	"testing"
)

// What's learned about one TV is saved for that one, also while another is the current TV.
func TestSaveTVConfOfANamedTV(t *testing.T) {
	const both = "default = 'living'\n\n[tv.living]\nkind = 'lg'\nhost = '192.0.2.8'\n\n[tv.bed]\nkind = 'lg'\nhost = '192.0.2.9'\n"
	for _, c := range []struct{ name, host, living, bed string }{
		{"bed", "192.0.2.9", "192.0.2.8", "192.0.2.9"},
		{"bed", "192.0.2.10", "192.0.2.8", "192.0.2.10"},
		{"", "192.0.2.10", "192.0.2.10", "192.0.2.9"},
		{"attic", "192.0.2.10", "192.0.2.8", "192.0.2.9"},
	} {
		root := t.TempDir()
		t.Setenv("HOME", root)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
		t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
		t.Setenv("BEAM_TV", "")
		if err := os.MkdirAll(filepath.Dir(ConfigFile()), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ConfigFile(), []byte(both), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := SaveTVConf(c.name, "lg", c.host, ""); err != nil {
			t.Fatal(err)
		}
		s, err := Settings()
		if err != nil {
			t.Fatal(err)
		}
		_, tvs := TVs(s)
		if living, bed := tvs["living"].Value("host"), tvs["bed"].Value("host"); living != c.living || bed != c.bed {
			t.Errorf("%q at %s: living is at %s, bed at %s", c.name, c.host, living, bed)
		}
	}
}
