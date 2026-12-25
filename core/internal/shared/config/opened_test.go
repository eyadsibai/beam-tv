package config

import (
	"os"
	"path/filepath"
	"testing"
)

// What a driver learned is saved on the line of the TV it was opened for: by its name, kind, address and
// MAC address, never by which TV is current.
func TestWhatsLearnedIsSavedForTheOpenedTV(t *testing.T) {
	const living = "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '192.0.2.8'\n"
	const bed = "[tv.bed]\nkind = 'lg'\nhost = '192.0.2.9'\n"
	const mac, other = "02:00:00:00:00:01", "02:00:00:00:00:02"
	opened := OpenedTV{Kind: "lg", Name: "bed", Host: "192.0.2.9"}
	known := opened
	known.MAC = mac
	for name, c := range map[string]struct {
		settings  string
		tv        OpenedTV
		host, mac string
		want      string // the settings after
		key       bool   // whether a key of the TV's is kept
	}{
		"its MAC address":               {living + bed, opened, "192.0.2.9", mac, living + bed + "mac = '" + mac + "'\n", true},
		"a new address":                 {living + bed, opened, "192.0.2.10", "", living + "[tv.bed]\nkind = 'lg'\nhost = '192.0.2.10'\n", true},
		"saved there already":           {living + bed + "mac = '" + mac + "'\n", opened, "192.0.2.9", mac, living + bed + "mac = '" + mac + "'\n", true},
		"removed":                       {living, opened, "192.0.2.9", mac, living, false},
		"only its name's start":         {living + "[tv.bedroom]\nkind = 'lg'\nhost = '192.0.2.9'\n", opened, "192.0.2.9", mac, living + "[tv.bedroom]\nkind = 'lg'\nhost = '192.0.2.9'\n", false},
		"another kind":                  {living + "[tv.bed]\nkind = 'roku'\nhost = '192.0.2.9'\n", opened, "192.0.2.9", mac, living + "[tv.bed]\nkind = 'roku'\nhost = '192.0.2.9'\n", false},
		"another TV at another address": {living + "[tv.bed]\nkind = 'lg'\nhost = '192.0.2.7'\n", opened, "192.0.2.9", mac, living + "[tv.bed]\nkind = 'lg'\nhost = '192.0.2.7'\n", false},
		"another TV by its MAC address": {living + bed + "mac = '" + other + "'\n", known, "192.0.2.9", mac, living + bed + "mac = '" + other + "'\n", false},
		"another's MAC address since":   {living + bed + "mac = '" + other + "'\n", opened, "192.0.2.9", mac, living + bed + "mac = '" + other + "'\n", true},
		"no name, with TVs set up":      {living, OpenedTV{Kind: "lg"}, "192.0.2.9", mac, living, true},
		"no name, and a TV called so":   {"[tv.lg]\nkind = 'lg'\nhost = '192.0.2.8'\n", OpenedTV{Kind: "lg", Host: "192.0.2.9"}, "192.0.2.9", mac, "[tv.lg]\nkind = 'lg'\nhost = '192.0.2.8'\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for k, v := range map[string]string{"HOME": root, "XDG_CONFIG_HOME": filepath.Join(root, "config"), "XDG_STATE_HOME": filepath.Join(root, "state"), "BEAM_TV": "bed"} {
				t.Setenv(k, v)
			}
			if err := os.MkdirAll(filepath.Dir(ConfigFile()), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ConfigFile(), []byte(c.settings), 0o600); err != nil {
				t.Fatal(err)
			}
			saved := false
			at := c.tv
			at.At = c.host
			if name == "a new address" {
				at.At = ""
			}
			if kept, err := KeepKey(at, func() error { saved = true; return nil }); err != nil || kept != c.key || saved != kept {
				t.Errorf("its key: kept %v, written %v, %v; want %v", kept, saved, err, c.key)
			}
			if err := LearnTV(c.tv, c.host, c.mac); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(ConfigFile()); string(b) != c.want {
				t.Errorf("the settings are\n%s\nwant\n%s", b, c.want)
			}
			at.At = c.host
			if set, err := SetOpenedTVFields(at, "", Field{"adbport", "5556"}); err != nil || set != (c.key && c.tv.Name != "") {
				t.Errorf("a field: set %v, %v", set, err)
			}
		})
	}
}
