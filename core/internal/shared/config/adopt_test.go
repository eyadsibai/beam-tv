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
			got, err := AdoptTV("androidtv", "192.0.2.9")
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
