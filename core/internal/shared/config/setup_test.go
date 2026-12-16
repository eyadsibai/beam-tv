package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAddTV(t *testing.T) {
	for _, c := range []struct{ name, before, host, after string }{
		{"the first", "", "192.0.2.9", "BEAM_TV_den='lg 192.0.2.9'\nBEAM_TV=den\n"},
		{"another", "BEAM_TV=box\nBEAM_TV_box='dlna 192.0.2.4'\n", "192.0.2.9", "BEAM_TV=box\nBEAM_TV_box='dlna 192.0.2.4'\nBEAM_TV_den='lg 192.0.2.9'\n"},
		{"again", "BEAM_TV=den\nBEAM_TV_den='lg 192.0.2.9 mac=aa speaker=kit'\n", "192.0.2.9", "BEAM_TV=den\nBEAM_TV_den='lg 192.0.2.9 mac=aa speaker=kit'\n"},
		{"at a new address", "BEAM_TV=den\nBEAM_TV_den='lg 192.0.2.8 mac=aa speaker=kit'\n", "192.0.2.9", "BEAM_TV=den\nBEAM_TV_den='lg 192.0.2.9 speaker=kit'\n"},
	} {
		sandbox(t)
		write(t, ConfigFile(), c.before)
		if err := AddTV("den", "lg", c.host); err != nil {
			t.Error(c.name, err)
		}
		if got := read(t, ConfigFile()); got != c.after {
			t.Errorf("%s:\n%s", c.name, got)
		}
	}
	sandbox(t)
	for _, host := range []string{"", "-x", "a b", "$(id)", "a'b", "a\nb", "a;b"} {
		if err := AddTV("den", "lg", host); err == nil {
			t.Errorf("%q", host)
		}
		if err := AddSpeaker("den", "heos", host); err == nil {
			t.Errorf("a speaker at %q", host)
		}
	}
	if err := AddSpeaker("a b", "heos", "192.0.2.9"); err == nil || exists(ConfigFile()) {
		t.Error(err)
	}
	if err := SetCast("den", "a b"); err == nil {
		t.Error("an odd cast=")
	}
}

// What was saved stays with a TV that's the same one, as far as can be told.
func TestNewTVOverAnother(t *testing.T) {
	for _, c := range []struct{ old, kind, want string }{
		{"lg", "lg", "lg 192.0.2.9 mac=aa adb=1 speaker=kit"},
		{"dlna", "samsung", "samsung 192.0.2.9 mac=aa adb=1 speaker=kit"},
		{"chromecast", "androidtv", "androidtv 192.0.2.9 mac=aa adb=1 speaker=kit"},
		{"lg", "dlna", "dlna 192.0.2.9 mac=aa adb=1 speaker=kit"},
		{"lg", "samsung", "samsung 192.0.2.9 speaker=kit"},
		{"androidtv", "lg", "lg 192.0.2.9 speaker=kit"},
	} {
		s := ParseSettings("BEAM_TV_den='" + c.old + " 192.0.2.9 mac=aa adb=1 speaker=kit'\n")
		if got := FormatTV(NewTV(s, "den", c.kind, "192.0.2.9")); got != c.want {
			t.Errorf("%s to %s: %s", c.old, c.kind, got)
		}
	}
	// Written by hand with no kind, it's an LG
	s := ParseSettings("BEAM_TV_den='host=192.0.2.9 mac=aa'\n")
	if got := FormatTV(NewTV(s, "den", "samsung", "192.0.2.9")); got != "samsung 192.0.2.9" {
		t.Error(got)
	}
}

// A TV that isn't paired in the end leaves the settings and its keys as they were.
func TestRestore(t *testing.T) {
	const box, den = "BEAM_TV=box\nBEAM_TV_box=\"dlna 192.0.2.4\"\n", "# the bedroom's\nBEAM_TV_den='lg 192.0.2.8 mac=aa speaker=kit'   # new\n"
	for _, c := range []struct {
		name   string
		before any // the config's text; nil: none
		do     func(t *testing.T)
		after  any
	}{
		{"no config", nil, func(*testing.T) {}, nil},
		{"an empty one", "", func(*testing.T) {}, ""},
		{"another TV", box, func(*testing.T) {}, box},
		{"no current TV", den, func(*testing.T) {}, den},
		{"set up before", den + box, func(*testing.T) {}, den + box},
		{"new, and made the current one meanwhile", box, func(t *testing.T) { use(t, "den") }, box},
		{"the first, and made the current one meanwhile", den, func(t *testing.T) { use(t, "den") }, den},
		{"made the current one meanwhile, not by setup", box + den, func(t *testing.T) { use(t, "den") },
			strings.Replace(box, "BEAM_TV=box", "BEAM_TV=den", 1) + den},
		{"its mac learned", box + den, func(t *testing.T) { SaveTVMAC("den", "lg", "192.0.2.9", "02:00:00:00:00:01") }, box + den},
		{"nothing changed but a speaker saved meanwhile", box, func(t *testing.T) { speaker(t) }, box + "BEAM_SPEAKER_kit='heos 192.0.2.7'\n"},
		{"a speaker saved meanwhile, and it's the current one", den + box, func(t *testing.T) { speaker(t); use(t, "den") },
			den + strings.Replace(box, "BEAM_TV=box", "BEAM_TV=den", 1) + "BEAM_SPEAKER_kit='heos 192.0.2.7'\n"},
		{"another picked meanwhile", "BEAM_TV_box=\"dlna 192.0.2.4\"\n", func(t *testing.T) { use(t, "box") }, "BEAM_TV_box=\"dlna 192.0.2.4\"\nBEAM_TV=box\n"},
		{"only a shell reads it", "if true; then\n  " + box + "fi\n", func(*testing.T) {}, "if true; then\n  " + box + "fi\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			shellBox(t)
			if text, ok := c.before.(string); ok {
				write(t, ConfigFile(), text)
			}
			key, other := filepath.Join(KeysDir(), "den.lg-client-key"), filepath.Join(KeysDir(), "den2.lg-client-key")
			old := time.Now().Add(-time.Hour).Truncate(time.Second)
			for _, p := range []string{key, other} {
				write(t, p, "old")
				os.Chtimes(p, old, old)
			}
			before, err := Remember("den")
			if err != nil {
				t.Fatal(err)
			}
			if err := AddTV("den", "lg", "192.0.2.9"); err != nil {
				t.Fatal(err)
			}
			write(t, key, "new")
			write(t, filepath.Join(KeysDir(), "den.lg-cert"), "new")
			write(t, other, "another TV's")
			c.do(t)
			if err := before.Restore(); err != nil {
				t.Fatal(err)
			}
			if want, there := c.after.(string); read(t, ConfigFile()) != want || exists(ConfigFile()) != there {
				t.Errorf("the config:\n%s", read(t, ConfigFile()))
			}
			st, err := os.Stat(key)
			if err != nil || read(t, key) != "old" || st.Mode().Perm() != 0o600 || !st.ModTime().Equal(old) {
				t.Error("its key:", read(t, key), st, err)
			}
			if exists(filepath.Join(KeysDir(), "den.lg-cert")) || read(t, other) != "another TV's" {
				t.Error("the keys")
			}
		})
	}
}

func use(t *testing.T, name string) {
	t.Helper()
	if _, err := UseTV(name); err != nil {
		t.Fatal(err)
	}
}

func speaker(t *testing.T) {
	t.Helper()
	if err := AddSpeaker("kit", "heos", "192.0.2.7"); err != nil {
		t.Fatal(err)
	}
}

// Only a shell reads it now, and something else has changed it too: it's left, and said.
func TestRestoreLeavesWhatItCantTell(t *testing.T) {
	shellBox(t)
	write(t, ConfigFile(), "A=1\n")
	before, err := Remember("den")
	if err != nil {
		t.Fatal(err)
	}
	now := "if true; then A=2; fi\nBEAM_TV_den='lg 192.0.2.9'\nBEAM_TV=den\n"
	write(t, ConfigFile(), now)
	if err := before.Restore(); !errors.As(err, new(Unsafe)) || !strings.Contains(err.Error(), "BEAM_TV_den") || read(t, ConfigFile()) != now {
		t.Errorf("%v\n%s", err, read(t, ConfigFile()))
	}
}

// A config only a shell reads, where what's added wouldn't count: not a byte of it changes.
func TestAddTVBesideShellCode(t *testing.T) {
	shellBox(t)
	for _, conf := range []string{"A=1\nreturn 0\n", "BEAM_TV_den=\"lg $(echo 192.0.2.8)\"\nB=1\n", "cat <<X >/dev/null\nX"} {
		write(t, ConfigFile(), conf)
		err := AddTV("den", "lg", "192.0.2.9")
		if got := read(t, ConfigFile()); err != nil && got != conf || err == nil && !strings.HasPrefix(got, conf) {
			t.Errorf("%q, %v:\n%s", conf, err, got)
		} else if strings.HasPrefix(conf, "A=1") && !errors.As(err, new(Unsafe)) {
			t.Error(err)
		}
	}
}
