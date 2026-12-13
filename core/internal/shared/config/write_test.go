package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// What lgtv learns about its TV is written as tvcommon.save_tv_conf writes it: checked by
// doing the same in a copy of each case with python3, and comparing the files.
func TestSaveTVConfMatchesPython(t *testing.T) {
	exe, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to compare with")
	}
	share, _ := filepath.Abs("../../../../.local/share/beam")
	cases := []struct {
		name, config, learned, host, mac string
		readOnly                         bool
	}{
		{"a new MAC", "# my TVs\nBEAM_TV=living\nBEAM_TV_living=\"lg 192.0.2.5\"\nX=1\n", "", "192.0.2.5", "aa:bb:cc:dd:ee:ff", false},
		{"a new address", "export BEAM_TV_living='lg 192.0.2.5 mac=aa:bb:cc:dd:ee:ff sonos=den'\n", "", "192.0.2.6", "", false},
		{"nothing new", "BEAM_TV_living=\"lg 192.0.2.5 mac=aa\"\n", "", "192.0.2.5", "aa", false},
		{"no TV yet", "# BEAM_TV=example\n", "", "192.0.2.7", "11:22:33:44:55:66", false},
		{"another kind", "BEAM_TV_box=\"samsung 192.0.2.8\"\n", "", "192.0.2.7", "", false},
		{"a read-only config", "BEAM_TV_living=\"lg 192.0.2.5\"\n", "BEAM_TV_living='lg 192.0.2.5 cast=x'\n", "192.0.2.5", "aa:bb", true},
		{"twice in the file", "BEAM_TV_living=\"lg 192.0.2.5\"\nBEAM_TV_living=\"lg 192.0.2.4\"\n", "", "192.0.2.9", "", false},
	}
	files := func(root string) [2]string {
		c, _ := os.ReadFile(filepath.Join(root, "config", "beam", "config"))
		l, _ := os.ReadFile(filepath.Join(root, "state", "beam", "learned"))
		return [2]string{string(c), string(l)}
	}
	setup := func(root string, c struct {
		name, config, learned, host, mac string
		readOnly                         bool
	}) {
		os.MkdirAll(filepath.Join(root, "config", "beam"), 0o755)
		os.MkdirAll(filepath.Join(root, "state", "beam"), 0o755)
		os.WriteFile(filepath.Join(root, "config", "beam", "config"), []byte(c.config), 0o644)
		os.WriteFile(filepath.Join(root, "state", "beam", "migrated"), nil, 0o644)
		if c.learned != "" {
			os.WriteFile(filepath.Join(root, "state", "beam", "learned"), []byte(c.learned), 0o644)
		}
		if c.readOnly {
			os.Chmod(filepath.Join(root, "config", "beam", "config"), 0o444)
			os.Chmod(filepath.Join(root, "config", "beam"), 0o555)
		}
	}
	if os.Getuid() == 0 {
		t.Log("as root, a read-only file is still writable: that case is only partly checked")
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			goRoot, pyRoot := t.TempDir(), t.TempDir()
			t.Cleanup(func() {
				os.Chmod(filepath.Join(goRoot, "config", "beam"), 0o755)
				os.Chmod(filepath.Join(pyRoot, "config", "beam"), 0o755)
			})
			setup(goRoot, c)
			setup(pyRoot, c)
			t.Setenv("HOME", goRoot)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(goRoot, "config"))
			t.Setenv("XDG_STATE_HOME", filepath.Join(goRoot, "state"))
			t.Setenv("BEAM_TV", "")
			if err := SaveTVConf("lg", c.host, c.mac); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, "-I", "-c", "import sys; sys.path.insert(0, "+py.Repr(share)+")\n"+
				"import tvcommon; tvcommon.save_tv_conf('lg', host=sys.argv[1] or None, mac=sys.argv[2] or None)", c.host, c.mac)
			cmd.Env = append(os.Environ(), "HOME="+pyRoot, "XDG_CONFIG_HOME="+filepath.Join(pyRoot, "config"),
				"XDG_STATE_HOME="+filepath.Join(pyRoot, "state"))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("python3: %v: %s", err, out)
			}
			if g, p := files(goRoot), files(pyRoot); g != p {
				t.Errorf("\n go     %q\n python %q", g, p)
			}
		})
	}
}

// A TV paired by its address is named and added as tvcommon.adopt_tv does it, checked the
// same way: the name given, and the files after.
func TestAdoptASamsungMatchesPython(t *testing.T) {
	exe, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to compare with")
	}
	share, _ := filepath.Abs("../../../../.local/share/beam")
	for _, c := range []struct{ name, config, want string }{
		{"the first TV", "", "samsung"},
		{"its name taken", "BEAM_TV=samsung\nBEAM_TV_samsung=\"samsung 192.0.2.8\"\n", "samsung2"},
		{"two taken", "BEAM_TV_samsung=\"lg 192.0.2.8\"\nBEAM_TV_samsung2=\"samsung 192.0.2.9\"\n", "samsung3"},
		{"there already", "BEAM_TV=x\nBEAM_TV_x=\"lg 192.0.2.9\"\nBEAM_TV_den=\"samsung 192.0.2.5 mac=aa sonos=arc\"\n", "den"},
		{"there as another kind", "BEAM_TV_tv=\"dlna 192.0.2.5 speaker=arc\"\n", "tv"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var files [2][2]string
			var names [2]string
			for i := range files {
				root := t.TempDir()
				conf, state := filepath.Join(root, "config"), filepath.Join(root, "state")
				os.MkdirAll(filepath.Join(conf, "beam"), 0o755)
				os.MkdirAll(filepath.Join(state, "beam"), 0o755)
				os.WriteFile(filepath.Join(state, "beam", "migrated"), nil, 0o644)
				if c.config != "" {
					os.WriteFile(filepath.Join(conf, "beam", "config"), []byte(c.config), 0o644)
				}
				t.Setenv("HOME", root)
				t.Setenv("XDG_CONFIG_HOME", conf)
				t.Setenv("XDG_STATE_HOME", state)
				t.Setenv("BEAM_TV", "")
				if i == 0 {
					if names[i], err = AdoptTV("samsung", "192.0.2.5", ""); err != nil {
						t.Fatal(err)
					}
				} else {
					out, err := exec.Command(exe, "-I", "-c", "import sys; sys.path.insert(0, "+py.Repr(share)+")\n"+
						"import tvcommon; print(tvcommon.adopt_tv('samsung', '192.0.2.5'), end='')").CombinedOutput()
					if err != nil {
						t.Fatalf("python3: %v: %s", err, out)
					}
					names[i] = string(out)
				}
				b, _ := os.ReadFile(filepath.Join(conf, "beam", "config"))
				l, _ := os.ReadFile(filepath.Join(state, "beam", "learned"))
				files[i] = [2]string{string(b), string(l)}
			}
			if names[0] != c.want || names[1] != c.want || files[0] != files[1] {
				t.Errorf("names %q, want %q\n go     %q\n python %q", names, c.want, files[0], files[1])
			}
		})
	}
}
