package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// nativeGolden is the canonical TOML projection of the previously frozen behavior corpus.
func nativeGolden(t *testing.T) []string {
	b, err := os.ReadFile("testdata/native.json")
	all := map[string][]string{}
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil || all[t.Name()] == nil {
		t.Fatalf("nothing recorded for %s: %v", t.Name(), err)
	}
	return all[t.Name()]
}

func sameNative(t *testing.T, got, want string) bool {
	t.Helper()
	a, err := parseTOML("actual.toml", got)
	if err != nil {
		t.Error(err)
		return false
	}
	b, err := parseTOML("expected.toml", want)
	if err != nil {
		t.Error(err)
		return false
	}
	if a.Len() != b.Len() {
		return false
	}
	an, _ := TVs(a)
	bn, _ := TVs(b)
	if !slices.Equal(an, bn) {
		return false
	}
	an, _ = Speakers(a)
	bn, _ = Speakers(b)
	if !slices.Equal(an, bn) {
		return false
	}
	for _, key := range b.Keys() {
		if !a.Has(key) {
			return false
		}
		if _, ok := namedPath(key); ok {
			if !reflect.DeepEqual(a.Record(key).vals, b.Record(key).vals) {
				return false
			}
		} else if a.Value(key) != b.Value(key) {
			return false
		}
	}
	return true
}

// Pairing by address writes the TV as tvcommon.adopt_tv wrote it: the file and the name.
func TestAdoptTVMatchesPython(t *testing.T) {
	for name, config := range map[string]string{
		"no config":             "",
		"a new TV":              "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '192.0.2.5'\nmac = 'aa'\n",
		"a new one of the kind": "[tv.androidtv]\nkind = 'androidtv'\nhost = '192.0.2.5'\nmac = 'aa'\nspeaker = 'den'\n[tv.androidtv2]\nkind = 'androidtv'\nhost = '192.0.2.6'\n",
		"at that address":       "default = 'other'\n[tv.other]\nkind = 'lg'\nhost = '192.0.2.5'\n[tv.den]\nkind = 'androidtv'\nhost = '192.0.2.9'\nmac = 'aa:bb'\nspeaker = 'den'\napi_port = 7000\nadb = true\n",
		"another kind there":    "[tv.den]\nkind = 'lg'\nhost = '192.0.2.9'\nmac = 'aa:bb'\nspeaker = 'den'\n",
		"an empty field":        "[tv.den]\nkind = 'androidtv'\nhost = '192.0.2.9'\nmac = ''\ncast = 'no'\n",
	} {
		t.Run(name, func(t *testing.T) {
			setup := func() string {
				root := t.TempDir()
				os.MkdirAll(filepath.Join(root, "config", "beam"), 0o755)
				os.MkdirAll(filepath.Join(root, "state", "beam"), 0o755)
				os.WriteFile(filepath.Join(root, "state", "beam", "migrated"), nil, 0o644)
				if config != "" {
					os.WriteFile(filepath.Join(root, "config", "beam", "config.toml"), []byte(config), 0o644)
				}
				return root
			}
			wrote := func(root string) string {
				b, _ := os.ReadFile(filepath.Join(root, "config", "beam", "config.toml"))
				return string(b)
			}
			want, goRoot := nativeGolden(t), setup()
			t.Setenv("HOME", goRoot)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(goRoot, "config"))
			t.Setenv("XDG_STATE_HOME", filepath.Join(goRoot, "state"))
			t.Setenv("BEAM_TV", "")
			got, err := AdoptTV("androidtv", "192.0.2.9", "")
			if err != nil {
				t.Fatal(err)
			}
			if g := wrote(goRoot); !sameNative(t, g, want[1]) || got != want[0] {
				t.Errorf("\n go     %s %q\n expected %s %q", got, g, want[0], want[1])
			}
		})
	}
}

func TestSaveTVMAC(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("BEAM_TV", "living")
	os.MkdirAll(ConfigDir(), 0o700)
	const before = "default = 'living'\n[tv.living]\nkind = 'androidtv'\nhost = '192.0.2.5'\nmac = 'aa'\n[tv.den]\nkind = 'androidtv'\nhost = '192.0.2.6'\nspeaker = 'x'\n[tv.lg]\nkind = 'lg'\nhost = '192.0.2.6'\n"
	for _, c := range []struct{ host, mac, after string }{ // (each for the TV at host)
		{"192.0.2.6", "bb", strings.Replace(before, "speaker = 'x'\n", "speaker = 'x'\nmac = 'bb'\n", 1)},
		{"192.0.2.6", "", before},
		{"192.0.2.5", "aa", before},
		{"192.0.2.5", "", before},
		{"192.0.2.7", "bb", before},
	} {
		os.WriteFile(ConfigFile(), []byte(before), 0o600)
		named := map[string]string{"192.0.2.5": "living", "192.0.2.6": "den"}[c.host]
		if err := SaveTVMAC(named, "androidtv", c.host, c.mac); err != nil {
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
	cast, first, second := "[tv.cast]\nkind = 'chromecast'\nhost = '192.0.2.9'\nspeaker = 'den'", "[tv.first]\nkind = 'androidtv'\nhost = '192.0.2.9'", "[tv.second]\nkind = 'androidtv'\nhost = '192.0.2.9'\nmac = 'aa'"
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
		t.Setenv("HOME", root)
		t.Setenv("XDG_CONFIG_HOME", root)
		t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
		os.MkdirAll(ConfigDir(), 0o700)
		os.WriteFile(ConfigFile(), []byte("default = 'cast'\n"+strings.Join(c.lines, "\n")+"\n"), 0o600)
		got, err := AdoptTV("androidtv", "192.0.2.9", c.named)
		b, _ := os.ReadFile(ConfigFile())
		if got != c.want || err != nil || !strings.Contains(string(b), "default = '"+c.want+"'\n") ||
			strings.Contains(string(b), cast) != (c.want != "cast") && len(c.lines) > 1 {
			t.Errorf("%q for %q: %q %v\n%s", c.lines, c.named, got, err, b)
		}
	}
}

// A kind by another of its names (tizen) is saved, named and matched as the one Beam uses.
func TestAdoptTVByAnAlias(t *testing.T) {
	for before, want := range map[string]string{
		"": "default = 'samsung'\n[tv.samsung]\nkind = 'samsung'\nhost = '192.0.2.9'\n",
		"[tv.cast]\nkind = 'chromecast'\nhost = '192.0.2.9'\n[tv.den]\nkind = 'samsung'\nhost = '192.0.2.9'\n": "default = 'den'\n[tv.cast]\nkind = 'chromecast'\nhost = '192.0.2.9'\n[tv.den]\nkind = 'samsung'\nhost = '192.0.2.9'\n",
	} {
		root := t.TempDir()
		t.Setenv("HOME", root)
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
		"kind = 'androidtv'\nhost = '192.0.2.6'\nmac = '02:00:00:00:00:0a'": "sets mac = '02:00:00:00:00:0a' on [tv.den]; set mac = '" + mac + "' there",
		"kind = 'androidtv'\nhost = '192.0.2.6'\nmac = '02-00-00-00-00-0B'": "",
		"kind = 'androidtv'\nhost = '192.0.2.6'\nmac = ''":                  "",
		"kind = 'androidtv'\nhost = '192.0.2.6'\nmac = 'unknown'":           "",
		"kind = 'androidtv'\nhost = '192.0.2.6'":                            "",
		"kind = 'androidtv'\nhost = '192.0.2.7'\nmac = '02:00:00:00:00:0a'": "",
		"kind = 'lg'\nhost = '192.0.2.6'\nmac = '02:00:00:00:00:0a'":        "",
	} {
		root := t.TempDir()
		t.Setenv("HOME", root)
		t.Setenv("XDG_CONFIG_HOME", root)
		t.Setenv("XDG_STATE_HOME", filepath.Join(root, "..", filepath.Base(root)+"-state"))
		t.Cleanup(func() { os.RemoveAll(filepath.Join(root, "..", filepath.Base(root)+"-state")) })
		os.MkdirAll(ConfigDir(), 0o700)
		os.WriteFile(ConfigFile(), []byte("[tv.den]\n"+conf+"\n"), 0o400)
		os.Chmod(ConfigDir(), 0o500)
		t.Cleanup(func() { os.Chmod(ConfigDir(), 0o700) })
		if ConfigWritable() {
			t.Skip("root writes what's read-only")
		}
		err := SaveTVMAC("den", "androidtv", "192.0.2.6", mac)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), ConfigFile()) ||
			!strings.HasSuffix(err.Error(), want)) {
			t.Errorf("%s: %v", conf, err)
		}
		os.Chmod(ConfigDir(), 0o700)
	}
}

// A TV's new address goes on its own line, whichever TV is the current one, and only while the old
// one is there.
func TestMoveTV(t *testing.T) {
	const other = "[tv.other]\nkind = 'samsung'\nhost = '192.0.2.6'\n"
	den := func(host string) string {
		return "default = 'other'\n" + other + "[tv.den] # ours\nkind = 'samsung'\nhost = '" + host + "'\nmac = '02:00:00:00:00:0a'\nspeaker = 'arc'\n"
	}
	for name, tc := range map[string]struct {
		kind, name, from, to string
		moved, fails         bool
	}{
		"moved":              {"samsung", "den", "192.0.2.5", "192.0.2.9", true, false},
		"changed meanwhile":  {"samsung", "den", "192.0.2.4", "192.0.2.9", false, false},
		"of another kind":    {"lg", "den", "192.0.2.5", "192.0.2.9", false, false},
		"gone":               {"samsung", "attic", "192.0.2.5", "192.0.2.9", false, false},
		"no name":            {"samsung", "", "192.0.2.5", "192.0.2.9", false, false},
		"where it was":       {"samsung", "den", "192.0.2.5", "192.0.2.5", false, false},
		"not an address":     {"samsung", "den", "192.0.2.5", "a b", false, true},
		"another TV's place": {"samsung", "den", "192.0.2.5", "192.0.2.6", true, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
				t.Setenv(k, filepath.Join(root, k))
			}
			t.Setenv("BEAM_TV", "")
			os.MkdirAll(ConfigDir(), 0o700)
			os.WriteFile(ConfigFile(), []byte(den("192.0.2.5")), 0o600)
			moved, err := MoveTV(tc.kind, tc.name, tc.from, tc.to)
			if moved != tc.moved || err != nil != tc.fails {
				t.Errorf("%v, %v", moved, err)
			}
			want := den("192.0.2.5")
			if tc.moved {
				want = den(tc.to)
			}
			if got, _ := os.ReadFile(ConfigFile()); string(got) != want {
				t.Errorf("the config is %q", got)
			}
		})
	}
}

// A read-only config that has the TV's address keeps it: the new one isn't saved where it wouldn't be
// read, and that's said, without the address, as it goes to the log. One without it leaves the address
// to what Beam learned, which can change.
func TestMoveTVInAReadOnlyConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		conf, learned string
		moved         bool
	}{
		"has the address": {"[tv.den]\nkind = 'samsung'\nhost = '192.0.2.5'\n", "", false},
		"learned":         {"default = 'den'\n", "BEAM_TV_den='samsung 192.0.2.5'\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
				t.Setenv(k, filepath.Join(root, k))
			}
			os.MkdirAll(ConfigDir(), 0o700)
			os.MkdirAll(StateDir(), 0o700)
			os.WriteFile(ConfigFile(), []byte(tc.conf), 0o400)
			if tc.learned != "" {
				os.WriteFile(LearnedFile(), []byte(tc.learned), 0o600)
			}
			if ConfigWritable() {
				t.Skip("root writes what's read-only")
			}
			moved, err := MoveTV("samsung", "den", "192.0.2.5", "192.0.2.9")
			if moved != tc.moved || (err == nil) != tc.moved || err != nil && strings.Contains(err.Error(), "192.0.2") {
				t.Errorf("%v, %v", moved, err)
			}
			got, _ := os.ReadFile(LearnedFile())
			if want := strings.Replace(tc.learned, "192.0.2.5", "192.0.2.9", 1); string(got) != want {
				t.Errorf("learned %q, want %q", got, want)
			}
		})
	}
}
