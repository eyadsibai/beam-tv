package pair

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWhatATVSaidIsForOneKeyAtOneAddress(t *testing.T) {
	file := filepath.Join(t.TempDir(), "living.samsung-token")
	is := func(when, key, host string, want bool) {
		t.Helper()
		if got := NotPaired(file, key, host); got != want {
			t.Errorf("%s: NotPaired(%q at %s) = %t", when, key, host, got)
		}
	}
	is("at first", "k1", "10.0.0.1", false)
	is("at first", "", "10.0.0.1", true)
	Refused(file, "k1", "10.0.0.1")
	is("refused", "k1", "10.0.0.1", true)
	is("refused", "k2", "10.0.0.1", false)
	is("refused", "k1", "10.0.0.2", false)
	if st, err := os.Stat(saidFile(file)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the note: %v %v", st, err)
	}
	Taken(file, "k1", "10.0.0.1")
	is("taken", "k1", "10.0.0.1", false)
	Taken(file, "", "10.0.0.1")
	is("in without a key", "", "10.0.0.1", false)
	is("in without a key", "", "10.0.0.2", true)
	Refused(file, "", "10.0.0.1")
	is("and out again", "", "10.0.0.1", true)
}
