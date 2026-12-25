package pair

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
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

func TestALetInIsForOneTV(t *testing.T) {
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
	is("moved", "tv1", "10.0.0.2", true, true)
	Refused(file, "", "10.0.0.1")
	is("refused", "tv1", "10.0.0.1", false, true)
	LetIn(file, "tv1", "10.0.0.1")
	Taken(file)
	is("given a key", "tv1", "10.0.0.1", false, false)
	LetIn(file, "", "10.0.0.1") // it doesn't say which TV it is
	is("nameless", "", "10.0.0.1", true, true)
	is("nameless, elsewhere", "", "10.0.0.2", false, true)
	is("nameless, now a TV that says", "tv1", "10.0.0.1", false, true)
}

// Undoing a setup puts what the TV said back with its key: gone when it's new, there when it was.
func TestUndoingASetupUndoesWhatTheTVSaid(t *testing.T) {
	for _, was := range []bool{false, true} {
		home := t.TempDir()
		for _, v := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"} {
			t.Setenv(v, home)
		}
		file := Path("lg", "den", "client-key")
		if was {
			Save(file, "k1")
			Refused(file, "k1", "10.0.0.1")
		}
		before, err := config.Remember("den")
		if err != nil {
			t.Fatal(err)
		}
		setup := config.TVSetup{NetworkRemote: func(string) bool { return true }, EndpointPort: func(string) int { return 0 }}
		if err := setup.AddTV("den", "lg", "10.0.0.1"); err != nil {
			t.Fatal(err)
		}
		if was { // setup paired it
			Save(file, "k2")
			Taken(file)
		} else {
			Refused(file, "k1", "10.0.0.1")
			Silent(file, "k1", "10.0.0.1", time.Now())
		}
		if err := before.Restore(); err != nil {
			t.Fatal(err)
		}
		if got := said(file) != ""; got != was {
			t.Errorf("a note before: %t, after undoing: %t", was, got)
		}
		if _, err := os.Stat(silentFile(file)); err == nil {
			t.Errorf("a silence during the setup is still noted (a note before: %t)", was)
		}
		if got := NotPaired(file, "k1", "10.0.0.1"); got != was {
			t.Errorf("a refused key before: %t, after undoing: %t", was, got)
		}
	}
}
