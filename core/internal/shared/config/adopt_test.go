package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// Pairing by address writes the TV as tvcommon.adopt_tv writes it: the same in a copy of
// each case with python3, and the files and the name compared.
func TestAdoptTVMatchesPython(t *testing.T) {
	exe, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to compare with")
	}
	share, _ := filepath.Abs("../../../../.local/share/beam")
	for name, config := range map[string]string{
		"no config":             "",
		"a new TV":              "BEAM_TV=living\nBEAM_TV_living=\"lg 192.0.2.5 mac=aa\"\n",
		"a new one of the kind": "BEAM_TV_androidtv=\"androidtv 192.0.2.5 mac=aa sonos=den\"\nBEAM_TV_androidtv2=\"androidtv 192.0.2.6\"\n",
		"at that address":       "BEAM_TV=other\nBEAM_TV_other=\"lg 192.0.2.5\"\nBEAM_TV_den=\"androidtv 192.0.2.9 mac=aa:bb sonos=den api_port=7000 adb=1\"\n",
		"another kind there":    "BEAM_TV_den=\"lg 192.0.2.9 mac=aa:bb sonos=den\"\n",
		"an empty field":        "BEAM_TV_den=\"androidtv 192.0.2.9 mac= cast=no\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			setup := func() string {
				root := t.TempDir()
				os.MkdirAll(filepath.Join(root, "config", "beam"), 0o755)
				os.MkdirAll(filepath.Join(root, "state", "beam"), 0o755)
				os.WriteFile(filepath.Join(root, "state", "beam", "migrated"), nil, 0o644)
				if config != "" {
					os.WriteFile(filepath.Join(root, "config", "beam", "config"), []byte(config), 0o644)
				}
				return root
			}
			wrote := func(root string) string {
				b, _ := os.ReadFile(filepath.Join(root, "config", "beam", "config"))
				return string(b)
			}
			goRoot, pyRoot := setup(), setup()
			t.Setenv("HOME", goRoot)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(goRoot, "config"))
			t.Setenv("XDG_STATE_HOME", filepath.Join(goRoot, "state"))
			t.Setenv("BEAM_TV", "")
			got, err := AdoptTV("androidtv", "192.0.2.9", "")
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, "-I", "-c", "import sys; sys.path.insert(0, "+py.Repr(share)+")\n"+
				"import tvcommon; tvcommon.adopt_tv('androidtv', '192.0.2.9'); print(tvcommon.settings()['BEAM_TV'], end='')")
			cmd.Env = append(os.Environ(), "HOME="+pyRoot, "XDG_CONFIG_HOME="+filepath.Join(pyRoot, "config"),
				"XDG_STATE_HOME="+filepath.Join(pyRoot, "state"))
			want, err := cmd.Output()
			if err != nil {
				t.Fatalf("python3: %v", err)
			}
			if g, p := wrote(goRoot), wrote(pyRoot); g != p || got != string(want) {
				t.Errorf("\n go     %s %q\n python %s %q", got, g, want, p)
			}
		})
	}
}

func TestSaveTVMAC(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("BEAM_TV", "living")
	os.MkdirAll(ConfigDir(), 0o700)
	const before = "BEAM_TV=living\nBEAM_TV_living=\"androidtv 192.0.2.5 mac=aa\"\nBEAM_TV_den=\"androidtv 192.0.2.6 sonos=x\"\n" +
		"BEAM_TV_lg=\"lg 192.0.2.6\"\n"
	for _, c := range []struct{ host, mac, after string }{
		{"192.0.2.6", "bb", strings.Replace(before, "\"androidtv 192.0.2.6 sonos=x\"", "'androidtv 192.0.2.6 sonos=x mac=bb'", 1)},
		{"192.0.2.6", "", before},
		{"192.0.2.5", "aa", before},
		{"192.0.2.5", "", before},
		{"192.0.2.7", "bb", before},
	} {
		os.WriteFile(ConfigFile(), []byte(before), 0o600)
		if err := SaveTVMAC("androidtv", c.host, c.mac); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(ConfigFile()); string(b) != c.after {
			t.Errorf("%s %q: %q", c.host, c.mac, b)
		}
	}
}

// Two lines at one address, a Chromecast's and an Android TV's (one box): the TV the pairing
// was for is taken, or one of its kind, whatever the order. tvcommon.adopt_tv took the first.
func TestAdoptTVOfTwoAtOneAddress(t *testing.T) {
	cast, first, second := `BEAM_TV_cast="chromecast 192.0.2.9 speaker=den"`, `BEAM_TV_first="androidtv 192.0.2.9"`, `BEAM_TV_second="androidtv 192.0.2.9 mac=aa"`
	for _, c := range []struct {
		lines       []string
		named, want string
	}{
		{[]string{cast, first, second}, "", "first"},
		{[]string{first, cast}, "", "first"},
		{[]string{cast, first, second}, "second", "second"},
		{[]string{second, cast, first}, "first", "first"},
		{[]string{cast}, "", "cast"}, // as adopt_tv: the line becomes the Android TV's
		{[]string{cast, first}, "gone", "first"},
	} {
		root := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", root)
		t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
		os.MkdirAll(ConfigDir(), 0o700)
		os.WriteFile(ConfigFile(), []byte("BEAM_TV=cast\n"+strings.Join(c.lines, "\n")+"\n"), 0o600)
		got, err := AdoptTV("androidtv", "192.0.2.9", c.named)
		b, _ := os.ReadFile(ConfigFile())
		if got != c.want || err != nil || !strings.Contains(string(b), "BEAM_TV="+c.want+"\n") ||
			strings.Contains(string(b), cast) != (c.want != "cast") && len(c.lines) > 1 {
			t.Errorf("%q for %q: %q %v\n%s", c.lines, c.named, got, err, b)
		}
	}
}

// A kind by another of its names (tizen) is saved, named and matched as the one Beam uses.
func TestAdoptTVByAnAlias(t *testing.T) {
	for before, want := range map[string]string{
		"": "BEAM_TV_samsung='samsung 192.0.2.9'\nBEAM_TV=samsung\n",
		"BEAM_TV_cast=\"chromecast 192.0.2.9\"\nBEAM_TV_den=\"samsung 192.0.2.9\"\n": "BEAM_TV_cast=\"chromecast 192.0.2.9\"\n" +
			"BEAM_TV_den=\"samsung 192.0.2.9\"\nBEAM_TV=den\n",
	} {
		root := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", root)
		t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
		os.MkdirAll(ConfigDir(), 0o700)
		os.WriteFile(ConfigFile(), []byte(before), 0o600)
		name, err := NameFor("tizen", "192.0.2.9", "")
		got, aerr := AdoptTV("tizen", "192.0.2.9", "")
		if b, _ := os.ReadFile(ConfigFile()); err != nil || aerr != nil || name != got || string(b) != want {
			t.Errorf("%q %v, %q %v:\n%q, want\n%q", name, err, got, aerr, b, want)
		}
	}
}

// A read-only config's own mac= wins over the one learned: that's said, with what to put there.
// A spelling of the same address, none, or what isn't one refuses no TV, so it's left alone.
func TestSaveTVMACInAReadOnlyConfig(t *testing.T) {
	const mac = "02:00:00:00:00:0b"
	for conf, want := range map[string]string{
		"androidtv 192.0.2.6 mac=02:00:00:00:00:0a": "sets mac=02:00:00:00:00:0a on BEAM_TV_den; put mac=" + mac + " there",
		"androidtv 192.0.2.6 mac=02-00-00-00-00-0B": "",
		"androidtv 192.0.2.6 mac=":                  "",
		"androidtv 192.0.2.6 mac=unknown":           "",
		"androidtv 192.0.2.6":                       "",
		"androidtv 192.0.2.7 mac=02:00:00:00:00:0a": "",
		"lg 192.0.2.6 mac=02:00:00:00:00:0a":        "",
	} {
		root := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", root)
		t.Setenv("XDG_STATE_HOME", filepath.Join(root, "..", filepath.Base(root)+"-state"))
		t.Cleanup(func() { os.RemoveAll(filepath.Join(root, "..", filepath.Base(root)+"-state")) })
		os.MkdirAll(ConfigDir(), 0o700)
		os.WriteFile(ConfigFile(), []byte("BEAM_TV_den=\""+conf+"\"\n"), 0o400)
		os.Chmod(ConfigDir(), 0o500)
		t.Cleanup(func() { os.Chmod(ConfigDir(), 0o700) })
		if ConfigWritable() {
			t.Skip("root writes what's read-only")
		}
		err := SaveTVMAC("androidtv", "192.0.2.6", mac)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), ConfigFile()) ||
			!strings.HasSuffix(err.Error(), want)) {
			t.Errorf("%s: %v", conf, err)
		}
		os.Chmod(ConfigDir(), 0o700)
	}
}
