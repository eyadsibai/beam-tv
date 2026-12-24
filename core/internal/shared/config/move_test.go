package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func movable(t *testing.T) (config string) {
	t.Helper()
	root := t.TempDir()
	for variable, dir := range map[string]string{"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_CACHE_HOME": "cache"} {
		t.Setenv(variable, filepath.Join(root, dir))
	}
	config = filepath.Join(root, "config")
	if err := os.MkdirAll(filepath.Join(config, "beam"), 0o700); err != nil {
		t.Fatal(err)
	}
	return config
}

// An older Beam that was running makes its folder again, just as it was moved from under it.
func TestMoveFoldersSaysWhenTheOldOneIsBack(t *testing.T) {
	base := movable(t)
	if err := os.WriteFile(filepath.Join(base, "beam", "config.toml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	swap := exchange
	t.Cleanup(func() { exchange = swap })
	exchange = func(string, string) error { return syscall.ENOSYS }
	real := rename
	t.Cleanup(func() { rename = real })
	rename = func(from, to string) error {
		if err := real(from, to); err != nil {
			return err
		}
		return os.Mkdir(from, 0o700)
	}
	left, err := MoveFolders(&bytes.Buffer{})
	if err != nil || len(left) != 1 || !strings.Contains(left[0].Error(), filepath.Join(base, "beam")+" again") {
		t.Errorf("left %v, %v", left, err)
	}
	if got := ConfigDir(); got != filepath.Join(base, "rimokon") {
		t.Errorf("the folder in use: %s", got)
	}
}

// Whoever looks for the folder while it's moved finds it, by the old name too: a Beam from
// before the rename, still running, never finds none and makes its own.
func TestMoveFoldersNeverLosesTheOldName(t *testing.T) {
	a, b := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	for _, dir := range []string{a, b} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := exchange(a, b); err != nil {
		if os.Getenv("CI") != "" || os.Getenv("RIMOKON_CONTRACT_STRICT") != "" {
			t.Fatalf("two folders can't be swapped: %v", err)
		}
		t.Skipf("two folders can't be swapped here: %v", err) // a package's build, on any file system
	}
	for range 200 {
		before := filepath.Join(movable(t), "beam")
		file := filepath.Join(before, "config.toml")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		looking, stop, missing := make(chan struct{}), make(chan struct{}), make(chan int)
		go func() {
			for n, first := 0, true; ; first = false {
				if _, err := os.Stat(file); err != nil {
					n++
				}
				if first {
					close(looking)
				}
				select {
				case <-stop:
					missing <- n
					return
				default:
				}
			}
		}()
		<-looking
		left, err := MoveFolders(&bytes.Buffer{})
		close(stop)
		if n := <-missing; n > 0 {
			t.Fatalf("the old name led nowhere %d times", n)
		}
		if err != nil || len(left) > 0 {
			t.Fatalf("left %v, %v", left, err)
		}
		if to, err := os.Readlink(before); err != nil || to != "rimokon" {
			t.Fatalf("the old name leads to %q (%v)", to, err)
		}
	}
}

// Stopped just before the swap, it's as if it hadn't begun, and running it again does it.
func TestMoveFoldersAfterStoppingBeforeTheSwap(t *testing.T) {
	base := movable(t)
	before, now := filepath.Join(base, "beam"), filepath.Join(base, "rimokon")
	if err := os.Symlink("rimokon", now); err != nil {
		t.Fatal(err)
	}
	if got := ConfigDir(); got != before {
		t.Errorf("the folder in use is %s", got)
	}
	if left, err := MoveFolders(&bytes.Buffer{}); err != nil || len(left) > 0 {
		t.Fatalf("left %v, %v", left, err)
	}
	if st, err := os.Lstat(now); err != nil || !st.IsDir() {
		t.Errorf("the new folder: %v, %v", st, err)
	}
	if to, _ := os.Readlink(before); to != "rimokon" {
		t.Errorf("the old name leads to %q", to)
	}
}

// Where the file system can't swap them, it's moved and the link made after.
func TestMoveFoldersWithoutASwap(t *testing.T) {
	base := movable(t)
	real := exchange
	t.Cleanup(func() { exchange = real })
	exchange = func(string, string) error { return syscall.EINVAL }
	if left, err := MoveFolders(&bytes.Buffer{}); err != nil || len(left) > 0 {
		t.Fatalf("left %v, %v", left, err)
	}
	if st, err := os.Lstat(filepath.Join(base, "rimokon")); err != nil || !st.IsDir() {
		t.Errorf("the new folder: %v, %v", st, err)
	}
	if to, _ := os.Readlink(filepath.Join(base, "beam")); to != "rimokon" {
		t.Errorf("the old name leads to %q", to)
	}
}

// A link that stays in the folder is no other tool's.
func TestMoveFoldersFollowsLinksWithin(t *testing.T) {
	base := movable(t)
	scenes := filepath.Join(base, "beam", "scenes")
	if err := os.Mkdir(scenes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scenes, "movie"), []byte("tv on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"film": "movie", "cinema": filepath.Join(scenes, "movie")} {
		if err := os.Symlink(to, filepath.Join(scenes, name)); err != nil {
			t.Fatal(err)
		}
	}
	if left, err := MoveFolders(&bytes.Buffer{}); err != nil || len(left) > 0 {
		t.Fatalf("left %v, %v", left, err)
	}
	for _, name := range []string{"film", "cinema"} {
		if text, err := os.ReadFile(filepath.Join(base, "rimokon", "scenes", name)); err != nil || string(text) != "tv on\n" {
			t.Errorf("%s: %q (%v)", name, text, err)
		}
	}
}

func TestEnvironmentTableTakesTheNewNames(t *testing.T) {
	d, err := parseTOML("config.toml", "[environment]\nRIMOKON_DEBUG = \"new\"\nBEAM_DEBUG = \"old\"\nBEAM_SONOS_PORT = \"1\"\nRIMOKON_FRESH = \"2\"\nDEBUG = \"mine\"\n")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"BEAM_DEBUG": "new", "BEAM_SONOS_PORT": "1", "BEAM_FRESH": "2", "DEBUG": "mine"} {
		if got := d.Value(key); got != want {
			t.Errorf("%s is %q, want %q", key, got, want)
		}
	}
	if d.Has("RIMOKON_DEBUG") {
		t.Error("RIMOKON_DEBUG is kept too: it would win in the programs rimokon runs")
	}
	for _, key := range []string{"RIMOKON_SCENES", "RIMOKON_TV", "RIMOKON_TEST_X"} { // as BEAM_SCENES and the like are
		if _, err := parseTOML("config.toml", "[environment]\n"+key+" = \"x\"\n"); err == nil {
			t.Errorf("%s was taken", key)
		}
	}
}

// An empty folder by the new name was seen, and something is put in it before it's removed: it
// stays, whole, and so does the old one.
func TestMoveFoldersOverOneThatFillsUp(t *testing.T) {
	base := movable(t)
	o := oldFolder{what: "settings", before: filepath.Join(base, "beam"), now: filepath.Join(base, "rimokon")}
	mine := filepath.Join(o.now, "mine")
	if err := os.Mkdir(o.now, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if moved, err := o.move(); moved || err == nil || !strings.Contains(err.Error(), "both "+o.before) {
		t.Errorf("moved %v, %v", moved, err)
	}
	if text, err := os.ReadFile(mine); err != nil || string(text) != "mine" {
		t.Errorf("the file: %q, %v", text, err)
	}
	if st, err := os.Lstat(o.before); err != nil || !st.IsDir() {
		t.Errorf("the old folder: %v, %v", st, err)
	}
}

// Two of the folders may be in the same place: that one is moved, and named, once.
func TestMoveFoldersInOnePlace(t *testing.T) {
	for _, by := range []string{"path", "link"} {
		t.Run(by, func(t *testing.T) {
			base := movable(t)
			if err := os.WriteFile(filepath.Join(base, "beam", "config.toml"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			state := base
			if by == "link" {
				state = filepath.Join(filepath.Dir(base), "same")
				if err := os.Symlink(base, state); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("XDG_STATE_HOME", state)
			if said := OldFolders(); len(said) != 1 {
				t.Errorf("doctor names %d: %v", len(said), said)
			}
			var out bytes.Buffer
			left, err := MoveFolders(&out)
			if err != nil || len(left) > 0 || strings.Count(out.String(), "moved ") != 1 {
				t.Errorf("said %q, left %v, %v", out.String(), left, err)
			}
			if to, err := os.Readlink(filepath.Join(base, "beam")); to != "rimokon" {
				t.Errorf("the old name leads to %q (%v)", to, err)
			}
		})
	}
}

func TestMoveHoldsScheduleWorkerLockWithoutASwap(t *testing.T) {
	movable(t)
	before := filepath.Join(os.Getenv("XDG_STATE_HOME"), "beam")
	if err := os.MkdirAll(filepath.Join(before, "schedule"), 0700); err != nil {
		t.Fatal(err)
	}
	real, swap := rename, exchange
	t.Cleanup(func() { rename, exchange = real, swap })
	exchange = func(string, string) error { return syscall.ENOSYS }
	gap := false
	rename = func(from, to string) error {
		if err := real(from, to); err != nil {
			return err
		}
		if from != before {
			return nil
		}
		gap = true
		if _, err := os.Lstat(from); !os.IsNotExist(err) {
			t.Fatalf("no gap: %v", err)
		}
		f, err := os.Open(filepath.Join(StateDir(), "schedule"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != syscall.EWOULDBLOCK {
			t.Errorf("worker could claim before the old link existed: %v", err)
		}
		return nil
	}
	if left, err := MoveFolders(&bytes.Buffer{}); err != nil || len(left) > 0 || !gap {
		t.Fatalf("gap %t, left %v, %v", gap, left, err)
	}
}
