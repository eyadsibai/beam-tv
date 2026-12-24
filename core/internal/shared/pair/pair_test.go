package pair

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKeys(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	p := Path("lg", "living", "client-key")
	if p != filepath.Join(cfg, "rimokon", "keys", "living.lg-client-key") {
		t.Errorf("path %s", p)
	}
	if Path("lg", "", "client-key") != filepath.Join(cfg, "rimokon", "keys", "lg.lg-client-key") {
		t.Error("with no TV set up, the kind names the file")
	}
	if _, ok := Load(p); ok {
		t.Error("a key before pairing")
	}
	if err := Save(p, "abc"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	os.WriteFile(p, []byte("abc\n"), 0o600)
	if k, ok := Load(p); !ok || k != "abc" {
		t.Errorf("loaded %q %v", k, ok)
	}
}

// Paired looks for a kind's key files, of which Android TV has two for every TV.
func TestPaired(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, c := range []struct {
		kind  string
		files []string
	}{
		{"lg", []string{"den.lg-client-key"}},
		{"samsung", []string{"den.samsung-token"}},
		{"androidtv", []string{"androidtv-cert.pem", "androidtv-key.pem"}},
	} {
		for _, f := range c.files {
			if is, known := Paired(c.kind, "den"); is || !known {
				t.Errorf("%s without %s: %v %v", c.kind, f, is, known)
			}
			path := filepath.Join(filepath.Dir(Path("lg", "den", "client-key")), f)
			for _, data := range []string{"", "a key"} {
				if is, _ := Paired(c.kind, "den"); is {
					t.Errorf("%s: %s is empty or missing", c.kind, f)
				}
				if err := Save(path, data); err != nil {
					t.Fatal(err)
				}
			}
		}
		if is, known := Paired(c.kind, "den"); !is || !known {
			t.Errorf("%s with its keys: %v %v", c.kind, is, known)
		}
		if is, _ := Paired(c.kind, "attic"); is != (c.kind == "androidtv") {
			t.Errorf("%s: another TV is paired: %v", c.kind, is)
		}
	}
	if is, known := Paired("chromecast", "den"); is || known {
		t.Errorf("chromecast: %v %v", is, known)
	}
}
