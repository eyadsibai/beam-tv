package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sandbox(t *testing.T) string {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_TV", "")
	t.Setenv("BEAM_SONOS", "")
	return dir
}

func TestParseSettings(t *testing.T) {
	t.Setenv("X", "ex")
	d := ParseSettings("A=1\nexport B=\"two $X\"\n# C=3\nD='unterminated\nA=again\nE=a\\ b # c\n")
	if got := strings.Join(d.Keys(), ","); got != "A,B,E" {
		t.Errorf("keys %s", got)
	}
	for k, want := range map[string]string{"A": "again", "B": "two ex", "E": "a b"} {
		if got := d.Value(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestLearnedUnderConfigFieldByField(t *testing.T) {
	sandbox(t)
	os.MkdirAll(filepath.Dir(ConfigFile()), 0o700)
	os.MkdirAll(filepath.Dir(LearnedFile()), 0o700)
	os.WriteFile(ConfigFile(), []byte("BEAM_TV_tv=\"lg 10.0.0.2\"\n"), 0o600)
	os.WriteFile(LearnedFile(), []byte("BEAM_TV_tv=\"lg 10.0.0.1 mac=aa\"\nOTHER=x\n"), 0o600)
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Value("BEAM_TV_tv"); got != "lg 10.0.0.2 mac=aa" {
		t.Errorf("merged TV = %q", got)
	}
	if got := s.Value("OTHER"); got != "x" {
		t.Errorf("OTHER = %q", got)
	}
}

func TestNotUTF8(t *testing.T) {
	sandbox(t)
	os.MkdirAll(filepath.Dir(ConfigFile()), 0o700)
	os.WriteFile(ConfigFile(), []byte("A=\xff\n"), 0o600)
	if _, err := Settings(); err == nil {
		t.Error("a config that isn't UTF-8 read without an error")
	}
}

func TestKeys(t *testing.T) {
	dir := sandbox(t)
	os.MkdirAll(filepath.Dir(ConfigFile()), 0o700)
	os.WriteFile(ConfigFile(), []byte("BEAM_TV=den\nBEAM_TV_den=\"lg 10.0.0.2\"\n"), 0o600)
	if got, want := TVSecret("lg", "client-key"), filepath.Join(dir, "config", "beam", "keys", "den.lg-client-key"); got != want {
		t.Errorf("TVSecret = %s, want %s", got, want)
	}
	if got := filepath.Base(TVSecret("samsung", "token")); got != "samsung.samsung-token" {
		t.Errorf("another kind's key = %s", got)
	}
	path := TVSecret("lg", "client-key")
	if err := WritePrivate(path, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	dst, _ := os.Stat(filepath.Dir(path))
	if st.Mode().Perm() != 0o600 || dst.Mode().Perm() != 0o700 {
		t.Errorf("modes: file %o, folder %o", st.Mode().Perm(), dst.Mode().Perm())
	}
	if data, _ := os.ReadFile(path); string(data) != "secret" {
		t.Errorf("read back %q", data)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("left temp files: %v", entries)
	}
}

func TestSlugAndPick(t *testing.T) {
	if got := Slug("Living Room!", "tv"); got != "living_room" {
		t.Errorf("Slug = %s", got)
	}
	if _, err := Pick("l", []string{"living", "lounge"}, "TV"); err == nil || err.Error() != "no TV called 'l' (several match)" {
		t.Errorf("Pick error = %v", err)
	}
}
