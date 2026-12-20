package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func sandbox(t *testing.T) string {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("BEAM_NO_DISCOVERY", "1")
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
	os.WriteFile(ConfigFile(), []byte("[tv.tv]\nkind = 'lg'\nhost = '127.0.0.2'\n"), 0o600)
	os.WriteFile(LearnedFile(), []byte("BEAM_TV_tv=\"lg 10.0.0.1 mac=aa\"\nOTHER=x\n"), 0o600)
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Value("BEAM_TV_tv"); got != "lg 127.0.0.2 mac=aa" {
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
	// no key file is guessed from a config that can't be read
	if got, err := TVSecret("lg", "client-key"); err == nil {
		t.Errorf("TVSecret with a config that isn't UTF-8 = %s", got)
	}
}

// The text of Python's UnicodeDecodeError for each way bytes aren't UTF-8 (checked against
// CPython: bytes.decode()).
func TestNotUTF8Text(t *testing.T) {
	for in, want := range map[string]string{
		"A=\xff\n":          "'utf-8' codec can't decode byte 0xff in position 2: invalid start byte",
		"\xe2\x82A":         "'utf-8' codec can't decode bytes in position 0-1: invalid continuation byte",
		"\xe2\x82":          "'utf-8' codec can't decode bytes in position 0-1: unexpected end of data",
		"\xe2":              "'utf-8' codec can't decode byte 0xe2 in position 0: unexpected end of data",
		"\xed\xa0\x80":      "'utf-8' codec can't decode byte 0xed in position 0: invalid continuation byte",
		"\xe0\x80":          "'utf-8' codec can't decode byte 0xe0 in position 0: invalid continuation byte",
		"\xf0\x90\x80A":     "'utf-8' codec can't decode bytes in position 0-2: invalid continuation byte",
		"\xf4\x90":          "'utf-8' codec can't decode byte 0xf4 in position 0: invalid continuation byte",
		"ok\xc0\xaf":        "'utf-8' codec can't decode byte 0xc0 in position 2: invalid start byte",
		"\xf0\x9f\x98":      "'utf-8' codec can't decode bytes in position 0-2: unexpected end of data",
		"é ok \xf0\x9f\x98": "'utf-8' codec can't decode bytes in position 6-8: unexpected end of data",
	} {
		if got := (NotUTF8{"x", []byte(in)}).Error(); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

func TestKeys(t *testing.T) {
	dir := sandbox(t)
	os.MkdirAll(filepath.Dir(ConfigFile()), 0o700)
	os.WriteFile(ConfigFile(), []byte("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.2'\n"), 0o600)
	if got, err := TVSecret("lg", "client-key"); err != nil || got != filepath.Join(dir, "config", "beam", "keys", "den.lg-client-key") {
		t.Errorf("TVSecret = %s, %v", got, err)
	}
	if got, err := TVSecret("samsung", "token"); err != nil || filepath.Base(got) != "samsung.samsung-token" {
		t.Errorf("another kind's key = %s, %v", got, err)
	}
	path, _ := TVSecret("lg", "client-key")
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
	if _, err := Pick("l", []string{"living", "lounge"}, "TV"); err == nil || err.Error() != "no TV called 'l' (several match: living, lounge)" {
		t.Errorf("Pick error = %v", err)
	}
}
