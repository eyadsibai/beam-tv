package naming

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPath(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(now, before string) error
		old  bool
	}{
		{"neither", func(string, string) error { return nil }, false},
		{"the old one", func(_, before string) error { return os.Mkdir(before, 0o700) }, true},
		{"the new one", func(now, _ string) error { return os.Mkdir(now, 0o700) }, false},
		{"both", func(now, before string) error {
			return cmpErr(os.MkdirAll(now+"/keys", 0o700), os.Mkdir(before, 0o700))
		}, false},
		{"both, the new one empty", func(now, before string) error { return cmpErr(os.Mkdir(now, 0o700), os.Mkdir(before, 0o700)) }, true},
		{"the new one empty, the old name a link to it", func(now, before string) error {
			return cmpErr(os.Mkdir(now, 0o700), os.Symlink("rimokon", before))
		}, false},
		{"the new one a link to an empty folder", func(now, before string) error {
			return cmpErr(os.Symlink(filepath.Dir(before)+"/empty", now), cmpErr(os.Mkdir(filepath.Dir(before)+"/empty", 0o700), os.Mkdir(before, 0o700)))
		}, false},
		{"the new one a file", func(now, before string) error { return cmpErr(os.WriteFile(now, nil, 0o600), os.Mkdir(before, 0o700)) }, false},
		{"the new one, a link to itself", func(now, before string) error {
			return cmpErr(os.Symlink("rimokon", now), os.Mkdir(before, 0o700))
		}, true},
		{"the old one, a link to nothing", func(_, before string) error { return os.Symlink("gone", before) }, true},
		{"the new one, a link to nothing", func(now, before string) error {
			return cmpErr(os.Symlink("gone", now), os.Mkdir(before, 0o700))
		}, false},
	} {
		base := t.TempDir()
		now, before := filepath.Join(base, "rimokon"), filepath.Join(base, "beam")
		if err := c.make(now, before); err != nil {
			t.Fatal(err)
		}
		want := now
		if c.old {
			want = before
		}
		if got := Path(base); got != want {
			t.Errorf("%s: %s, want %s", c.name, got, want)
		}
	}
}

func cmpErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// A process that has run since before the move finds the folder where it is now.
func TestPathIsNotRemembered(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "beam"), 0o700); err != nil {
		t.Fatal(err)
	}
	before := Path(base)
	if err := os.Rename(before, filepath.Join(base, "rimokon")); err != nil {
		t.Fatal(err)
	}
	if got := Path(base); got != filepath.Join(base, "rimokon") {
		t.Errorf("after the move: %s", got)
	}
}

func TestSettle(t *testing.T) {
	for k, v := range map[string]string{"BEAM_T_ONLY_OLD": "old", "RIMOKON_T_ONLY_NEW": "new",
		"BEAM_T_BOTH": "old", "RIMOKON_T_BOTH": "new", "BEAM_T_EMPTIED": "old", "RIMOKON_T_EMPTIED": "",
		"BEAM_T_EMPTY": "", "RIMOKON_": "not one"} {
		t.Setenv(k, v)
	}
	old := settle()
	for k, want := range map[string]string{"BEAM_T_ONLY_OLD": "old", "BEAM_T_ONLY_NEW": "new", "BEAM_T_BOTH": "new",
		"BEAM_T_EMPTIED": "", "BEAM_T_EMPTY": "", "RIMOKON_": "not one"} {
		if got, set := os.LookupEnv(k); !set || got != want {
			t.Errorf("%s is %q (set: %t), want %q", k, got, set, want)
		}
	}
	for _, k := range []string{"RIMOKON_T_ONLY_NEW", "RIMOKON_T_BOTH", "RIMOKON_T_EMPTIED", "BEAM_T_UNSET"} {
		if got, set := os.LookupEnv(k); set {
			t.Errorf("%s is still set, to %q", k, got)
		}
	}
	os.Unsetenv("BEAM_T_ONLY_NEW") // (t.Setenv knows nothing of it)
	for _, k := range []string{"BEAM_T_ONLY_OLD", "BEAM_T_EMPTY"} {
		if !slices.Contains(old, k) {
			t.Errorf("%s isn't among the old names: %q", k, old)
		}
	}
	for _, k := range []string{"BEAM_T_BOTH", "BEAM_T_ONLY_NEW", "BEAM_T_EMPTIED"} {
		if slices.Contains(old, k) {
			t.Errorf("%s is among the old names: %q", k, old)
		}
	}
}
