package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// SetTVFields writes what tvcommon.set_tv_fields does, and refuses what it refuses.
func TestSetTVFieldsMatchesPython(t *testing.T) {
	exe, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to compare with")
	}
	share, _ := filepath.Abs("../../../../.local/share/beam")
	const atv = "BEAM_TV=den\n# mine\nBEAM_TV_den=\"androidtv 192.0.2.5 mac=aa %s\"\nX=1\n"
	on := []Field{{"adb", "1"}, {"adbport", "41000"}}
	off := []Field{{"adb", ""}, {"adbport", ""}}
	port := []Field{{"adbport", "42000"}}
	for name, c := range map[string]struct {
		config, learned, requires string
		fields                    []Field
		readOnly                  bool
		fails                     string
	}{
		"set":                          {strings.Replace(atv, "%s", "", 1), "", "", on, false, ""},
		"changed":                      {strings.Replace(atv, "%s", "adb=1 adbport=5", 1), "", "", on, false, ""},
		"the same":                     {strings.Replace(atv, "%s", "adb=1 adbport=41000", 1), "", "", on, false, ""},
		"taken away":                   {strings.Replace(atv, "%s", "adb=1 adbport=5", 1), "", "", off, false, ""},
		"taken away, learned too":      {strings.Replace(atv, "%s", "adb=1", 1), "BEAM_TV_den='androidtv 192.0.2.5 adb=1 adbport=5 cast=x'\n", "", off, false, ""},
		"learned, with nothing to go":  {strings.Replace(atv, "%s", "adb=1", 1), "BEAM_TV_den='androidtv 192.0.2.5 cast=x'\n", "", off, false, ""},
		"learned, set":                 {strings.Replace(atv, "%s", "", 1), "BEAM_TV_den='androidtv 192.0.2.5 adb=1 cast=x'\n", "", on, false, ""},
		"still on":                     {strings.Replace(atv, "%s", "adb=1 adbport=5", 1), "", "adb", port, false, ""},
		"turned off meanwhile":         {strings.Replace(atv, "%s", "", 1), "", "adb", port, false, ""},
		"off in words":                 {strings.Replace(atv, "%s", "adb=no adbport=5", 1), "", "adb", port, false, ""},
		"another kind":                 {"BEAM_TV=den\nBEAM_TV_den=\"lg 192.0.2.5\"\n", "", "", on, false, ""},
		"no such TV":                   {"BEAM_SPEAKER_x=\"sonos 192.0.2.5\"\n", "", "", on, false, ""},
		"read-only":                    {strings.Replace(atv, "%s", "", 1), "BEAM_TV_den='androidtv 192.0.2.5 cast=x'\n", "", on, true, ""},
		"read-only, and it says so":    {strings.Replace(atv, "%s", "adb=1 adbport=41000", 1), "", "", on, true, ""},
		"read-only, and it says other": {strings.Replace(atv, "%s", "adb=1 adbport=5", 1), "", "", off, true, "sets adb=1, adbport=5 on BEAM_TV_den; edit it there"},
		"read-only, one of them":       {strings.Replace(atv, "%s", "adb=1 adbport=5", 1), "", "", on, true, "sets adbport=5 on BEAM_TV_den; edit it there"},
		"not a value":                  {strings.Replace(atv, "%s", "", 1), "", "", []Field{{"adbport", "1 x=2"}}, false, "not a value for adbport: '1 x=2'"},
	} {
		t.Run(name, func(t *testing.T) {
			if c.readOnly && os.Getuid() == 0 {
				t.Skip("root writes read-only files")
			}
			var after, said [2]string
			for i := range 2 { // Go, then Python
				root := t.TempDir()
				conf, state := filepath.Join(root, "config", "beam"), filepath.Join(root, "state", "beam")
				os.MkdirAll(conf, 0o755)
				os.MkdirAll(state, 0o755)
				os.WriteFile(filepath.Join(conf, "config"), []byte(c.config), 0o644)
				os.WriteFile(filepath.Join(state, "migrated"), nil, 0o644)
				if c.learned != "" {
					os.WriteFile(filepath.Join(state, "learned"), []byte(c.learned), 0o644)
				}
				if c.readOnly {
					os.Chmod(filepath.Join(conf, "config"), 0o444)
					os.Chmod(conf, 0o555)
					t.Cleanup(func() { os.Chmod(conf, 0o755) })
				}
				t.Setenv("HOME", root)
				t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
				t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
				t.Setenv("BEAM_TV", "")
				if i == 0 {
					if err := SetTVFields("androidtv", "den", c.requires, c.fields...); err != nil {
						said[i] = err.Error()
					}
				} else {
					var kw []string
					for _, f := range c.fields {
						kw = append(kw, f.Key+"="+py.Repr(f.Value))
					}
					req := ""
					if c.requires != "" {
						req = py.Repr(c.requires) + ","
					}
					out, err := exec.Command(exe, "-I", "-c", "import sys; sys.path.insert(0, "+py.Repr(share)+")\nimport tvcommon\n"+
						"try: tvcommon.set_tv_fields('androidtv', ("+req+"), "+strings.Join(kw, ", ")+")\n"+
						"except (ValueError, tvcommon.ReadOnlyConfig) as e: print(e, end='')").CombinedOutput()
					if err != nil {
						t.Fatalf("python3: %v: %s", err, out)
					}
					said[i] = string(out)
				}
				a, _ := os.ReadFile(filepath.Join(conf, "config"))
				b, _ := os.ReadFile(filepath.Join(state, "learned"))
				after[i] = string(a) + "\n--\n" + string(b)
				said[i] = strings.ReplaceAll(said[i], root, "ROOT")
			}
			if after[0] != after[1] || said[0] != said[1] {
				t.Errorf("\n go     %q %q\n python %q %q", after[0], said[0], after[1], said[1])
			}
			if (said[0] != "") != (c.fails != "") || !strings.HasSuffix(said[0], c.fails) {
				t.Errorf("said %q, not %q", said[0], c.fails)
			}
		})
	}
}

func TestFlagOn(t *testing.T) {
	for v, want := range map[string]bool{"1": true, "yes": true, " NO ": false, "0": false, "off": false, "False": false, "": false} {
		if FlagOn(v) != want {
			t.Errorf("%q: %v", v, !want)
		}
	}
}

// A config that isn't text is an error, and nothing changes.
func TestSetTVFieldsNotText(t *testing.T) {
	root := t.TempDir()
	conf, state := filepath.Join(root, "config", "beam"), filepath.Join(root, "state", "beam")
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("BEAM_TV", "")
	os.MkdirAll(conf, 0o755)
	os.MkdirAll(state, 0o755)
	os.WriteFile(filepath.Join(state, "migrated"), nil, 0o644)
	const line = "BEAM_TV=den\nBEAM_TV_den=\"androidtv 192.0.2.5\"\n"
	for _, texts := range [][2]string{{line + "#\xff\n", ""}, {line, "#\xff\n"}} {
		files := [2]string{filepath.Join(conf, "config"), filepath.Join(state, "learned")}
		for i, f := range files {
			os.WriteFile(f, []byte(texts[i]), 0o644)
		}
		if err := SetTVFields("androidtv", "den", "", Field{"adb", "1"}); err == nil {
			t.Errorf("%q: no error", texts)
		}
		for i, f := range files {
			if b, _ := os.ReadFile(f); string(b) != texts[i] {
				t.Errorf("%q: %s is now %q", texts, f, b)
			}
		}
	}
}
