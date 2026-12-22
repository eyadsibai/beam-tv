package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func movable(t *testing.T) (config string) {
	t.Helper()
	root := t.TempDir()
	for variable, dir := range map[string]string{"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_CACHE_HOME": "cache"} {
		t.Setenv(variable, filepath.Join(root, dir))
	}
	config = filepath.Join(root, "config")
	if err := os.MkdirAll(filepath.Join(config, "beam"), 0o700); err != nil {
		t.Fatal(err)
	}
	return config
}

// An older Beam that was running makes its folder again, just as it was moved from under it.
func TestMoveFoldersSaysWhenTheOldOneIsBack(t *testing.T) {
	base := movable(t)
	real := rename
	t.Cleanup(func() { rename = real })
	rename = func(from, to string) error {
		if err := real(from, to); err != nil {
			return err
		}
		return os.Mkdir(from, 0o700)
	}
	left, err := MoveFolders(&bytes.Buffer{})
	if err != nil || len(left) != 1 || !strings.Contains(left[0].Error(), filepath.Join(base, "beam")+" again") {
		t.Errorf("left %v, %v", left, err)
	}
	if got := ConfigDir(); got != filepath.Join(base, "rimokon") {
		t.Errorf("the folder in use: %s", got)
	}
}

// A link that stays in the folder is no other tool's.
func TestMoveFoldersFollowsLinksWithin(t *testing.T) {
	base := movable(t)
	scenes := filepath.Join(base, "beam", "scenes")
	if err := os.Mkdir(scenes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scenes, "movie"), []byte("tv on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"film": "movie", "cinema": filepath.Join(scenes, "movie")} {
		if err := os.Symlink(to, filepath.Join(scenes, name)); err != nil {
			t.Fatal(err)
		}
	}
	if left, err := MoveFolders(&bytes.Buffer{}); err != nil || len(left) > 0 {
		t.Fatalf("left %v, %v", left, err)
	}
	for _, name := range []string{"film", "cinema"} {
		if text, err := os.ReadFile(filepath.Join(base, "rimokon", "scenes", name)); err != nil || string(text) != "tv on\n" {
			t.Errorf("%s: %q (%v)", name, text, err)
		}
	}
}

func TestEnvironmentTableTakesTheNewNames(t *testing.T) {
	d, err := parseTOML("config.toml", "[environment]\nRIMOKON_DEBUG = \"new\"\nBEAM_DEBUG = \"old\"\nBEAM_SONOS_PORT = \"1\"\nRIMOKON_FRESH = \"2\"\nDEBUG = \"mine\"\n")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"BEAM_DEBUG": "new", "BEAM_SONOS_PORT": "1", "BEAM_FRESH": "2", "DEBUG": "mine"} {
		if got := d.Value(key); got != want {
			t.Errorf("%s is %q, want %q", key, got, want)
		}
	}
	if d.Has("RIMOKON_DEBUG") {
		t.Error("RIMOKON_DEBUG is kept too: it would win in the programs beam runs")
	}
	for _, key := range []string{"RIMOKON_SCENES", "RIMOKON_TV", "RIMOKON_TEST_X"} { // as BEAM_SCENES and the like are
		if _, err := parseTOML("config.toml", "[environment]\n"+key+" = \"x\"\n"); err == nil {
			t.Errorf("%s was taken", key)
		}
	}
}
