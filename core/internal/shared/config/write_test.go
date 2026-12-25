package config

import (
	"os"
	"path/filepath"

	"testing"
)

// What lgtv learns about its TV is written as tvcommon.save_tv_conf wrote it.
func TestSaveTVConfMatchesPython(t *testing.T) {
	cases := []struct {
		name, config, learned, host, mac string
		readOnly                         bool
	}{
		{"a new MAC", "# my TVs\ndefault = 'living'\n[tv.living]\nkind = 'lg'\nhost = '192.0.2.5'\n[environment]\nX = '1'\n", "", "192.0.2.5", "aa:bb:cc:dd:ee:ff", false},
		{"a new address", "[tv.living]\nkind = 'lg'\nhost = '192.0.2.5'\nmac = 'aa:bb:cc:dd:ee:ff'\nspeaker = 'den'\n", "", "192.0.2.6", "", false},
		{"nothing new", "[tv.living]\nkind = 'lg'\nhost = '192.0.2.5'\nmac = 'aa'\n", "", "192.0.2.5", "aa", false},
		{"no TV yet", "# default = 'example'\n", "", "192.0.2.7", "11:22:33:44:55:66", false},
		{"another kind", "[tv.box]\nkind = 'samsung'\nhost = '192.0.2.8'\n", "", "192.0.2.7", "", false},
		{"a read-only config", "[tv.living]\nkind = 'lg'\nhost = '192.0.2.5'\n", "BEAM_TV_living='lg 192.0.2.5 cast=x'\n", "192.0.2.5", "aa:bb", true},
	}
	files := func(root string) [2]string {
		c, _ := os.ReadFile(filepath.Join(root, "config", "beam", "config.toml"))
		l, _ := os.ReadFile(filepath.Join(root, "state", "beam", "learned"))
		return [2]string{string(c), string(l)}
	}
	setup := func(root string, c struct {
		name, config, learned, host, mac string
		readOnly                         bool
	}) {
		os.MkdirAll(filepath.Join(root, "config", "beam"), 0o755)
		os.MkdirAll(filepath.Join(root, "state", "beam"), 0o755)
		os.WriteFile(filepath.Join(root, "config", "beam", "config.toml"), []byte(c.config), 0o644)
		os.WriteFile(filepath.Join(root, "state", "beam", "migrated"), nil, 0o644)
		if c.learned != "" {
			os.WriteFile(filepath.Join(root, "state", "beam", "learned"), []byte(c.learned), 0o644)
		}
		if c.readOnly {
			os.Chmod(filepath.Join(root, "config", "beam", "config.toml"), 0o444)
			os.Chmod(filepath.Join(root, "config", "beam"), 0o555)
		}
	}
	if os.Getuid() == 0 {
		t.Log("as root, a read-only file is still writable: that case is only partly checked")
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want, goRoot := nativeGolden(t), t.TempDir()
			t.Cleanup(func() {
				os.Chmod(filepath.Join(goRoot, "config", "beam"), 0o755)
			})
			setup(goRoot, c)
			t.Setenv("HOME", goRoot)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(goRoot, "config"))
			t.Setenv("XDG_STATE_HOME", filepath.Join(goRoot, "state"))
			t.Setenv("BEAM_TV", "")
			name := "living"
			if c.name == "no TV yet" {
				name = ""
			}
			if err := LearnTV(OpenedTV{Kind: "lg", Name: name, Host: "192.0.2.5"}, c.host, c.mac); err != nil {
				t.Fatal(err)
			}
			if g := files(goRoot); !sameNative(t, g[0], want[0]) || g[1] != want[1] {
				t.Errorf("\n go     %q\n python %q", g, want)
			}
		})
	}
}

// A TV paired by its address is named and added as tvcommon.adopt_tv did it: the name given,
// and the files after.
func TestAdoptASamsungMatchesPython(t *testing.T) {
	for _, c := range []struct{ name, config, want string }{
		{"the first TV", "", "samsung"},
		{"its name taken", "default = 'samsung'\n[tv.samsung]\nkind = 'samsung'\nhost = '192.0.2.8'\n", "samsung2"},
		{"two taken", "[tv.samsung]\nkind = 'lg'\nhost = '192.0.2.8'\n[tv.samsung2]\nkind = 'samsung'\nhost = '192.0.2.9'\n", "samsung3"},
		{"there already", "default = 'x'\n[tv.x]\nkind = 'lg'\nhost = '192.0.2.9'\n[tv.den]\nkind = 'samsung'\nhost = '192.0.2.5'\nmac = 'aa'\nspeaker = 'arc'\n", "den"},
		{"there as another kind", "[tv.tv]\nkind = 'dlna'\nhost = '192.0.2.5'\nspeaker = 'arc'\n", "tv"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			conf, state := filepath.Join(root, "config"), filepath.Join(root, "state")
			os.MkdirAll(filepath.Join(conf, "beam"), 0o755)
			os.MkdirAll(filepath.Join(state, "beam"), 0o755)
			os.WriteFile(filepath.Join(state, "beam", "migrated"), nil, 0o644)
			if c.config != "" {
				os.WriteFile(filepath.Join(conf, "beam", "config.toml"), []byte(c.config), 0o644)
			}
			t.Setenv("HOME", root)
			t.Setenv("XDG_CONFIG_HOME", conf)
			t.Setenv("XDG_STATE_HOME", state)
			t.Setenv("BEAM_TV", "")
			name, err := AdoptTV("samsung", "192.0.2.5", "")
			if err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(filepath.Join(conf, "beam", "config.toml"))
			l, _ := os.ReadFile(filepath.Join(state, "beam", "learned"))
			if got, want := []string{name, string(b), string(l)}, nativeGolden(t); name != c.want || (!sameNative(t, got[1], want[1]) || got[0] != want[0] || got[2] != want[2]) {
				t.Errorf("want %q\n go     %q\n python %q", c.want, got, want)
			}
		})
	}
}
