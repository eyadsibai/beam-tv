package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The settings tests provide setup facts without linking any network drivers.
// The drivers package separately verifies the actual profiles of every kind.
var testSetup = TVSetup{
	NetworkRemote: func(kind string) bool {
		return kind == "lg" || kind == "androidtv" || kind == "samsung"
	},
	EndpointPort: func(string) int { return 0 },
}

func TestAddTV(t *testing.T) {
	const box = "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.4'\n"
	const den = "[tv.den]\nkind = 'lg'\nhost = '192.0.2.9'\n"
	const linked = "default = 'den'\n" + den + "mac = 'aa'\nspeaker = 'kit'\n"
	for _, c := range []struct{ name, before, host, after string }{
		{"the first", "", "192.0.2.9", "default = 'den'\n" + den},
		{"another", box, "192.0.2.9", box + den},
		{"again", linked, "192.0.2.9", linked},
		{"at a new address", strings.Replace(linked, "192.0.2.9", "192.0.2.8", 1), "192.0.2.9", "default = 'den'\n" + den + "speaker = 'kit'\n"},
	} {
		sandbox(t)
		write(t, ConfigFile(), c.before)
		if err := testSetup.AddTV("den", "lg", c.host); err != nil {
			t.Error(c.name, err)
		}
		if got := read(t, ConfigFile()); got != c.after {
			t.Errorf("%s:\n%s", c.name, got)
		}
	}
	sandbox(t)
	for _, host := range []string{"", "-x", "a b", "$(id)", "a'b", "a\nb", "a;b"} {
		if err := testSetup.AddTV("den", "lg", host); err == nil {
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

func TestSetCastUsesNativeFieldName(t *testing.T) {
	sandbox(t)
	if err := SetCast("den", "a b"); err == nil || err.Error() != "cast field takes letters, digits and -, not \"a b\"" {
		t.Errorf("invalid cast field: %v", err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write read-only files")
	}
	write(t, ConfigFile(), "[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.1'\ncast = 'old'\n")
	if err := os.Chmod(ConfigFile(), 0o400); err != nil {
		t.Fatal(err)
	}
	var ro ReadOnlyConfig
	if err := SetCast("den", "new"); !errors.As(err, &ro) || !strings.Contains(err.Error(), "sets the cast field for den") {
		t.Errorf("read-only cast field: %v", err)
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
		s, err := parseTOML(ConfigFile(), "[tv.den]\nkind = '"+c.old+"'\nhost = '192.0.2.9'\nmac = 'aa'\nadb = true\nspeaker = 'kit'\n")
		if err != nil {
			t.Fatal(err)
		}
		if got := FormatTV(testSetup.NewTV(s, "den", c.kind, "192.0.2.9")); got != c.want {
			t.Errorf("%s to %s: %s", c.old, c.kind, got)
		}
	}
	// Written by hand with no kind, it's an LG
	s, err := parseTOML(ConfigFile(), "[tv.den]\nhost = '192.0.2.9'\nmac = 'aa'\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatTV(testSetup.NewTV(s, "den", "samsung", "192.0.2.9")); got != "samsung 192.0.2.9" {
		t.Error(got)
	}
}

// A TV that isn't paired in the end leaves the settings and its keys as they were.
func TestRestore(t *testing.T) {
	const boxTable = "[tv.box]\nkind = 'dlna'\nhost = '192.0.2.4'\n"
	const box = "default = 'box'\n" + boxTable
	const den = "# the bedroom's\n[tv.den]\nkind = 'lg'\nhost = '192.0.2.8' # new\nmac = 'aa'\nspeaker = 'kit'\n"
	const beforeBoth = "default = 'box'\n" + den + boxTable
	const sp = "[speaker.kit]\nkind = 'heos'\nhost = '192.0.2.7'\n"
	for _, c := range []struct {
		name   string
		before any
		do     func(t *testing.T)
		after  any
	}{
		{"no config", nil, func(*testing.T) {}, nil},
		{"an empty one", "", func(*testing.T) {}, ""},
		{"another TV", box, func(*testing.T) {}, box},
		{"no current TV", den, func(*testing.T) {}, den},
		{"set up before", beforeBoth, func(*testing.T) {}, beforeBoth},
		{"new, and made the current one meanwhile", box, func(t *testing.T) { use(t, "den") }, box},
		{"the first, and made the current one meanwhile", den, func(t *testing.T) { use(t, "den") }, den},
		{"made the current one meanwhile, not by setup", box + den, func(t *testing.T) { use(t, "den") }, strings.Replace(box, "default = 'box'", "default = 'den'", 1) + den},
		{"its mac learned", box + den, func(t *testing.T) { SaveTVMAC("den", "lg", "192.0.2.9", "aa:bb:cc:dd:ee:ff") }, box + den},
		{"nothing changed but a speaker saved meanwhile", box, func(t *testing.T) { speaker(t) }, box + sp},
		{"a speaker saved meanwhile, and it's the current one", beforeBoth, func(t *testing.T) { speaker(t); use(t, "den") }, strings.Replace(beforeBoth, "default = 'box'", "default = 'den'", 1) + sp},
		{"another picked meanwhile", boxTable, func(t *testing.T) { use(t, "box") }, box},
	} {
		t.Run(c.name, func(t *testing.T) {
			sandbox(t)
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
			if err := testSetup.AddTV("den", "lg", "192.0.2.9"); err != nil {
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
	for _, target := range []struct {
		name  string
		path  func() string
		now   string
		label string
	}{
		{"native", ConfigFile, "if true; then A=2; fi\n[tv.den]\nkind = 'lg'\nhost = '192.0.2.9'\n", "tv.den"},
		{"learned", LearnedFile, "if true; then A=2; fi\nBEAM_TV_den='lg 192.0.2.9'\n", "BEAM_TV_den"},
	} {
		t.Run(target.name, func(t *testing.T) {
			sandbox(t)
			write(t, ConfigFile(), "[environment]\nA = '1'\n")
			write(t, LearnedFile(), "A=1\n")
			before, err := Remember("den")
			if err != nil {
				t.Fatal(err)
			}
			write(t, target.path(), target.now)
			err = before.Restore()
			var unsafe Unsafe
			if !errors.As(err, &unsafe) || unsafe.Why != "something else changed it meanwhile; take "+target.label+" out yourself" || unsafe.ForLog() != "something else changed it meanwhile; take a setting out yourself" || read(t, target.path()) != target.now {
				t.Errorf("%v\n%s", err, read(t, target.path()))
			}
		})
	}
}

// Setup saves changed settings only when the actual file is still plain.
func TestAddTVRefusesNonplainFile(t *testing.T) {
	sandbox(t)
	for _, conf := range []string{"default = [\n", "[tv.den]\nkind = 5\n", "cat <<X >/dev/null\nX"} {
		write(t, ConfigFile(), conf)
		if err := testSetup.AddTV("den", "lg", "192.0.2.9"); !errors.As(err, new(NotPlain)) || read(t, ConfigFile()) != conf {
			t.Errorf("setup on %q: %v, left %q", conf, err, read(t, ConfigFile()))
		}
	}
}
