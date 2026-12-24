//go:build linux || darwin

package settings

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestUse_ItChangesOneLineAndKeepsTheRest(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	if err := os.Chmod(h.Path(configFile), 0o640); err != nil {
		t.Fatal(err)
	}
	h.Beam("use", "bedroom").Want(0, "commands now go to bedroom\n", "")
	h.wantConf(strings.Replace(usual, "default = 'living'\n", "default = 'bedroom'\n", 1))
	if m := h.mode(configFile); m != 0o640 {
		t.Errorf("the config's mode is %o, want 640", m)
	}
	entries, err := os.ReadDir(h.Path("config/beam"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.toml" { // no half-written file left
		t.Errorf("config/beam has %v", entries)
	}
	if h.exists(learnedFile) {
		t.Error("something was learned")
	}
	if r := h.Beam("tvs"); !strings.Contains(r.Out, "* bedroom") {
		t.Errorf("beam tvs: %q", r.Out)
	}
}

func TestUse_TheStartOfANameOrTheNameAsPeopleWriteIt(t *testing.T) {
	h := newHome(t)
	h.write(strings.Replace(usual, "[tv.bed2]", "[tv.living_room]", 1), nil)
	for _, c := range []struct{ word, name string }{{"bedr", "bedroom"}, {"Living Room", "living_room"},
		{"living", "living"}, {"LIVING_R", "living_room"}} {
		h.Beam("use", c.word).Want(0, "commands now go to "+c.name+"\n", "")
		if !strings.Contains(h.conf(), "\ndefault = '"+c.name+"'\n") {
			t.Errorf("beam use %q: the config is %q", c.word, h.conf())
		}
	}
	h.write("[tv.the_television_in_the_lo]\nkind = 'lg'\nhost = '127.0.0.20'\n", nil) // setup cuts a name at 24 letters
	h.Beam("use", "The television in the lobby").Want(0, "commands now go to the_television_in_the_lo\n", "")
}

func TestUse_ANameThatIsntThere(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	for _, c := range []struct{ word, why string }{{"garage", known}, {"samsung", known},
		{"be", "several match: bedroom, bed2"}, {"", known}} {
		h.Beam("use", c.word).Want(2, "", "beam: no TV called '"+c.word+"' ("+c.why+")\n")
	}
	h.wantConf(usual)
	h.write("", nil)
	h.Beam("use", "living").Want(2, "", "beam: no TV called 'living' (known: none yet; run: rimokon setup)\n")
}

func TestUse_Usage(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	for _, args := range [][]string{{"use"}, {"use", "living", "bedroom"}} {
		h.Beam(args...).Want(1, "", "beam: usage: rimokon use <tv>   (see: rimokon tvs)\n")
	}
	h.wantConf(usual)
}

func TestUse_ItPutsRightACurrentTVThatsGone(t *testing.T) {
	// Every other command stops with a current TV that's gone
	h := newHome(t)
	h.write(strings.Replace(usual, "default = 'living'", "default = 'garage'", 1), nil)
	h.Beam("use", "bed2").Want(0, "commands now go to bed2\n", "")
	h.wantConf(strings.Replace(usual, "default = 'living'", "default = 'bed2'", 1))
	h.Beam("-t", "garage", "use", "living").Want(0, "commands now go to living\n", "")
	h.wantConf(usual)
	h.With("BEAM_TV=garage").Beam("use", "living").Want(0, "commands now go to living\n", "")
}

func TestUse_ASettingWrittenTwiceOrCommentedOut(t *testing.T) {
	h := newHome(t)
	tvAB := "[tv.a]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.b]\nkind = 'lg'\nhost = '127.0.0.21'\n"
	invalid := "default = 'a'\ndefault = 'a'\n" + tvAB
	h.write(invalid, nil)
	h.Beam("use", "b").WantMatch(2, "", ".*invalid TOML settings\n")
	h.wantConf(invalid)
	for _, c := range []struct{ before, after string }{
		{"# default = 'a'\n", "# default = 'a'\ndefault = 'b'\n"},
		{"# default = 'x'\ndefault = 'a'\n", "# default = 'x'\ndefault = 'b'\n"},
		{"", "default = 'b'\n"},
	} {
		h.write(c.before+tvAB, nil)
		h.Beam("use", "b").Want(0, "commands now go to b\n", "")
		h.wantConf(c.after + tvAB)
	}
}

func TestUse_ALinkedConfigIsWrittenThrough(t *testing.T) {
	h := newHome(t)
	h.File("dotfiles", usual, 0o600)
	h.remove(configFile)
	if err := os.Symlink(h.Path("dotfiles"), h.Path(configFile)); err != nil {
		t.Fatal(err)
	}
	h.Beam("use", "bed2").Want(0, "commands now go to bed2\n", "")
	if fi, err := os.Lstat(h.Path(configFile)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the config isn't a link any more: %v", err)
	}
	if got, want := h.read("dotfiles"), strings.Replace(usual, "default = 'living'", "default = 'bed2'", 1); got != want {
		t.Errorf("the file linked to is %q, want %q", got, want)
	}
}

func TestUse_WithoutAConfigItMakesOne(t *testing.T) {
	h := newHome(t)
	h.remove(configFile)
	h.mkdir("state/beam", 0o700)
	h.File(learnedFile, `BEAM_TV_den="dlna 127.0.0.50"`+"\n", 0o600)
	h.Beam("use", "den").Want(0, "commands now go to den\n", "")
	h.wantConf("default = 'den'\n")
	if m := h.mode(configFile); m != 0o600 {
		t.Errorf("the config's mode is %o, want 600", m)
	}
}

func TestUse_AReadOnlyConfigLearnsBesideIt(t *testing.T) {
	h := newHome(t)
	text := strings.Replace(usual, "default = 'living'\n", "", 1)
	real := h.readOnly(text, nil)
	h.Beam("use", "bed2").Want(0, "commands now go to bed2\n", "")
	if got := readAbs(t, real); got != text {
		t.Errorf("the read-only file is now %q", got)
	}
	if got := h.read(learnedFile); got != "BEAM_TV=bed2\n" {
		t.Errorf("learned %q", got)
	}
	if r := h.Beam("tvs"); !strings.Contains(r.Out, "* bed2") {
		t.Errorf("beam tvs: %q", r.Out)
	}
}

func TestUse_AReadOnlyConfigThatNamesTheCurrentTV(t *testing.T) {
	h := newHome(t)
	real := h.readOnly(usual, nil)
	h.Beam("use", "bed2").Want(2, "", h.readOnlyWhy("sets this"))
	if got := readAbs(t, real); got != usual {
		t.Errorf("the read-only file is now %q", got)
	}
	if h.exists(learnedFile) {
		t.Error("something was learned")
	}
}

func TestUse_AConfigThatCantBeReadIsNeverOverwritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	h := newHome(t)
	h.write(usual, nil)
	must(t, os.Chmod(h.Path(configFile), 0o200))
	if r := h.Beam("use", "bed2"); r.Code == 0 {
		t.Errorf("beam use bed2 with a config it can't read: exit 0, %q", r.Out)
	}
	must(t, os.Chmod(h.Path(configFile), 0o600))
	h.wantConf(usual)
}

func TestUse_OneChangeAtATime(t *testing.T) {
	// The lock every Beam program takes around a change: settings.lock in the state folder,
	// flock. The bar, beam web and the tools change settings on their own
	h := newHome(t)
	h.write(usual, nil)
	h.mkdir("state/beam", 0o700)
	lock, err := os.OpenFile(h.Path("state/beam/settings.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	must(t, err)
	defer lock.Close()
	must(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	p := h.Start("use", "bed2")
	time.Sleep(3 * time.Second)
	if p.Ended() {
		t.Error("beam use ended while another held the settings' lock")
	}
	h.wantConf(usual)
	must(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN))
	p.Wait().Want(0, "commands now go to bed2\n", "")
	h.wantConf(strings.Replace(usual, "default = 'living'", "default = 'bed2'", 1))
}

func TestUse_ChangesSideBySideAllLand(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	runs := [][]string{{"use", "bedroom"}, {"-t", "bed2", "link", "den"}, {"-t", "living", "link", "none"},
		{"logs", "--debug-on"}}
	ps := make([]*contract.Process, len(runs))
	for i, args := range runs {
		ps[i] = h.Start(args...)
	}
	for i, p := range ps {
		if r := p.Wait(); r.Code != 0 || r.Err != "" {
			t.Errorf("beam %s: exit %d, %q", runs[i], r.Code, r.Err)
		}
	}
	text := h.conf()
	for _, line := range []string{"default = 'bedroom'", "[tv.bed2]\nkind = 'samsung'\nhost = '127.0.0.31'\nspeaker = 'den'\n# [tv.attic]",
		"[tv.living]\nmac = 'aa:bb:cc:dd:ee:ff' # the big one\nkind = 'lg'\nhost = '127.0.0.20'", "debug = true", "dlna_port = 8765"} {
		if !strings.Contains(text, "\n"+line+"\n") {
			t.Errorf("the config has no %q line: %q", line, text)
		}
	}
}

func readAbs(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return string(b)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
