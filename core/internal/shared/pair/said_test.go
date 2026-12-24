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
	Taken(file)
	is("taken", "k1", "10.0.0.1", false)
}

func TestALetInIsForOneTVAtOneAddress(t *testing.T) {
	file := filepath.Join(t.TempDir(), "living.samsung-token")
	is := func(when, tv, host string, wantIn, wantNoted bool) {
		t.Helper()
		if in, noted := WithoutKey(file, tv, host); in != wantIn || noted != wantNoted {
			t.Errorf("%s: WithoutKey(%s at %s) = %t, %t", when, tv, host, in, noted)
		}
	}
	is("at first", "tv1", "10.0.0.1", false, false)
	LetIn(file, "tv1", "10.0.0.1")
	is("let in", "tv1", "10.0.0.1", true, true)
	is("let in", "tv2", "10.0.0.1", false, true)
	is("let in", "tv1", "10.0.0.2", false, true)
	Refused(file, "", "10.0.0.1")
	is("refused", "tv1", "10.0.0.1", false, true)
	LetIn(file, "tv1", "10.0.0.1")
	Taken(file)
	is("given a key", "tv1", "10.0.0.1", false, false)
}
