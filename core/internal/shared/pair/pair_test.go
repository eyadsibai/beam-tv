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
