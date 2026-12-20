package config

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// Concurrent migrations wait for the same settings lock.
func TestTheMoveTakesTheLock(t *testing.T) {
	dir := sandbox(t)
	write(t, filepath.Join(dir, "config", "media", "config"), "MEDIA_SONOS=192.0.2.40\n")
	unlock, err := lockSettings()
	if err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	done := make(chan error)
	go func() { done <- Migrate(&said) }()
	select {
	case err := <-done:
		t.Fatalf("it didn't wait: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	write(t, migratedMarker(), "")
	unlock()
	if err := <-done; err != nil || said.Len() > 0 || exists(ConfigFile()) {
		t.Errorf("%v, said %q; a config: %v", err, &said, exists(ConfigFile()))
	}
}

// A partial write or scene copy must leave the previous files whole.
func TestAFullDisk(t *testing.T) {
	const child = "TEST_FULL_DISK"
	if os.Getenv(child) == "" { // in a process of its own, as the limit is for all this one writes
		cmd := exec.Command(os.Args[0], "-test.run=^TestAFullDisk$", "-test.v")
		cmd.Env = append(os.Environ(), child+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: TestAFullDisk") {
			t.Errorf("%v\n%s", err, out)
		}
		return
	}
	sandbox(t)
	text := strings.Repeat("# a comment\n", 1000) + "A=1\n"
	write(t, ConfigFile(), text)
	key := filepath.Join(KeysDir(), "tv.lg-client-key")
	write(t, key, "old")
	if err := os.Chmod(key, 0o644); err != nil {
		t.Fatal(err)
	}
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Skip(err)
	}
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 4096, Max: old.Max}); err != nil {
		t.Skip(err)
	}
	if err := saveSetting("A", "2"); err == nil || read(t, ConfigFile()) != text {
		t.Errorf("%v; %d bytes left of %d", err, len(read(t, ConfigFile())), len(text))
	}
	if left, _ := filepath.Glob(filepath.Join(ConfigDir(), ".config.*")); len(left) > 0 {
		t.Errorf("left beside it: %v", left)
	}

	// The private-file writer must preserve the complete previous key and clean up
	// its temporary file when a replacement hits the real file-size limit.
	if err := WritePrivate(key, []byte(text)); err == nil || read(t, key) != "old" {
		t.Errorf("private file failed write: %v, %q", err, read(t, key))
	}
	if files, err := os.ReadDir(KeysDir()); err != nil || len(files) != 1 || files[0].Name() != filepath.Base(key) {
		t.Errorf("key directory after failed write: %v %v", files, err)
	}
	if err := WritePrivate(key, []byte("new")); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{key: 0o600, KeysDir(): 0o700} {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != want {
			t.Errorf("private path %s: %v %v", path, st, err)
		}
	}
	if read(t, key) != "new" {
		t.Error("private key retry did not replace the contents")
	}

	// Nor is a copy of the old scenes that was cut short taken for them: it's made again
	src, dst := filepath.Join(oldDir("media"), "scenes"), filepath.Join(ConfigDir(), "scenes")
	write(t, filepath.Join(src, "a"), "tv on\n")
	if err := os.Symlink("a", filepath.Join(src, "b")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src, "c"), text)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 4096, Max: old.Max}); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(io.Discard); err == nil || exists(dst) || exists(migratedMarker()) {
		t.Errorf("%v; the scenes are there: %v, and it's done: %v", err, exists(dst), exists(migratedMarker()))
	}
	if left, _ := filepath.Glob(filepath.Join(ConfigDir(), ".scenes.*")); len(left) > 0 {
		t.Errorf("left beside them: %v", left)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(io.Discard); err != nil || read(t, filepath.Join(dst, "b")) != "tv on\n" || read(t, filepath.Join(dst, "c")) != text {
		t.Errorf("again: %v", err)
	}
}

func TestTheGroupIsKept(t *testing.T) {
	sandbox(t)
	write(t, ConfigFile(), "A=1\n")
	groups, _ := os.Getgroups()
	for _, g := range groups {
		if g == os.Getgid() || os.Chown(ConfigFile(), -1, g) != nil {
			continue
		}
		if err := os.Chmod(ConfigFile(), 0o640); err != nil {
			t.Fatal(err)
		}
		if err := saveSetting("A", "2"); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(ConfigFile())
		if err != nil || int(st.Sys().(*syscall.Stat_t).Gid) != g || st.Mode().Perm() != 0o640 {
			t.Errorf("%v %v, want group %d", st, err, g)
		}
		return
	}
	t.Skip("no second group")
}

func TestRemovingWhatWasLearned(t *testing.T) {
	sandbox(t)
	for only, left := range map[string]string{"": "\n", "other": "A=1\n", "1": "\n"} {
		write(t, LearnedFile(), "A=1\n")
		if err := changeSettings(func(c *change) error { return c.remove("A", only) }); err != nil || read(t, LearnedFile()) != left {
			t.Errorf("%q: %v, left %q", only, err, read(t, LearnedFile()))
		}
	}
}

func TestBothFilesOrNeither(t *testing.T) {
	sandbox(t)
	const conf, learned = "BEAM_TV_a='lg 192.0.2.1'\nBEAM_TV=a\n", "if true; then\nBEAM_TV_a='lg 192.0.2.1'\nfi\n"
	write(t, ConfigFile(), conf)
	write(t, LearnedFile(), learned)
	write(t, filepath.Join(KeysDir(), "a.lg-client-key"), "k")
	if _, err := ForgetTV("a"); err == nil {
		t.Error("forgot it")
	}
	if c, l := read(t, ConfigFile()), read(t, LearnedFile()); c != conf || l != learned || read(t, filepath.Join(KeysDir(), "a.lg-client-key")) != "k" {
		t.Errorf("left %q and %q", c, l)
	}
}

// The config is moved first, and a retry can finish a change to the learned file.
func TestAFileThatCantBeMovedIntoPlace(t *testing.T) {
	t.Cleanup(func() { rename = os.Rename })
	const conf, learned = "BEAM_TV=a\nBEAM_TV_a='lg 192.0.2.1'\nBEAM_TV_b='lg 192.0.2.2'\n", "BEAM_TV_a='lg 192.0.2.1 mac=x'\n"
	for _, stuck := range []func() string{ConfigFile, LearnedFile} {
		sandbox(t)
		write(t, ConfigFile(), conf)
		write(t, LearnedFile(), learned)
		key := filepath.Join(KeysDir(), "a.lg-client-key")
		write(t, key, "k")
		rename = func(from, to string) error {
			if to == resolve(stuck()) {
				return errors.New("busy")
			}
			return os.Rename(from, to)
		}
		_, err := ForgetTV("a")
		wantErr, wantConf := "busy", conf
		if stuck() == LearnedFile() {
			wantErr = resolve(ConfigFile()) + " is changed, but " + resolve(LearnedFile()) + " isn't; do it again to finish it: busy"
			wantConf = "BEAM_TV=b\nBEAM_TV_b='lg 192.0.2.2'\n"
		}
		if err == nil || err.Error() != wantErr || read(t, ConfigFile()) != wantConf || read(t, LearnedFile()) != learned || read(t, key) != "k" {
			t.Errorf("%v; left %q and %q", err, read(t, ConfigFile()), read(t, LearnedFile()))
		}
		rename = os.Rename
		if _, err := ForgetTV("a"); err != nil || strings.Contains(read(t, ConfigFile())+read(t, LearnedFile()), "_a=") || exists(key) {
			t.Errorf("again: %v; left %q and %q", err, read(t, ConfigFile()), read(t, LearnedFile()))
		}
	}
}

// An opaque old shell suffix must be copied without dropping its lines.
func TestOldSettingsThatStay(t *testing.T) {
	sandbox(t)
	for old, want := range map[string]string{
		"MEDIA_TV=lg\n# CAST_HOST=x\nA=1\n":              "A=1\n",
		"MEDIA_TV=lg\nA=$(x)\nexport CAST_HOST=tv\n":     "A=$(x)\nexport CAST_HOST=tv\n",
		"CAST_HOST=tv\nMEDIA_VIDEO_DIRS='/a\n/b'\n":      "MEDIA_VIDEO_DIRS='/a\n/b'\n",
		"MEDIA_VIDEO_DIRS=/a:\\\n/b\nMEDIA_TV=lg\n":      "MEDIA_VIDEO_DIRS=/a:\\\n/b\nMEDIA_TV=lg\n",
		"cat <<E\nMEDIA_TV=lg\nE\n":                      "cat <<E\nMEDIA_TV=lg\nE\n",
		"if true; then\nMEDIA_TV=lg\nCAST_HOST=tv\nfi\n": "if true; then\nMEDIA_TV=lg\nCAST_HOST=tv\nfi\n",
	} {
		if got := withoutOldSettings(old); got != want {
			t.Errorf("%q: %q, not %q", old, got, want)
		}
	}
}

func TestUnset(t *testing.T) {
	sandbox(t)
	write(t, ConfigFile(), "# A=0\nA=1\nB=2\nexport A=3")
	drop := func(c *change) error { return c.remove("A", "") }
	if err := changeSettings(drop); err != nil {
		t.Fatal(err)
	}
	if got := read(t, ConfigFile()); got != "# A=0\nB=2\n" {
		t.Errorf("%q", got)
	}
	write(t, ConfigFile(), "B=2") // nothing to drop: not a byte changes
	if err := changeSettings(drop); err != nil || read(t, ConfigFile()) != "B=2" {
		t.Errorf("%v, %q", err, read(t, ConfigFile()))
	}
}
