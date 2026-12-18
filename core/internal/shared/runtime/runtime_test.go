package runtime

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// TestMain gives every test here a scratch home and runtime folder: nothing here touches
// the user's own.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "beam-runtime-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"BEAM_TV": "", "BEAM_NO_DISCOVERY": "1"} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !st.IsDir() || st.Mode().Perm() != want {
		t.Errorf("%s: mode %v, want directory %04o", path, st.Mode(), want)
	}
}

func TestDirUsesPrivateRuntimeFolder(t *testing.T) {
	for _, slash := range []string{"", "/"} {
		root := t.TempDir()
		t.Setenv("XDG_RUNTIME_DIR", root+slash)
		path, err := Dir("cast")
		want := filepath.Join(root, "cast")
		if err != nil || path != want {
			t.Fatalf("Dir: %q, %v; want %q", path, err, want)
		}
		wantMode(t, path, 0o700)
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if got, err := Dir("cast"); err != nil || got != want {
			t.Fatalf("Dir on an existing directory: %q, %v; want %q", got, err, want)
		}
		wantMode(t, path, 0o700)
	}
}

func TestDirWithoutXDGFallsBackPrivately(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	tool := fmt.Sprintf("beam-rt-test-%d-%d", os.Getpid(), time.Now().UnixNano())
	if goruntime.GOOS == "darwin" {
		root := t.TempDir()
		t.Setenv("TMPDIR", root)
		path, err := Dir(tool)
		if want := filepath.Join(root, tool); err != nil || path != want {
			t.Fatalf("Dir: %q, %v; want %q", path, err, want)
		}
		wantMode(t, path, 0o700)
		return
	}
	base := "/tmp/" + tool + "-" + strconv.Itoa(os.Getuid())
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	// Start without the directory itself, as a new tool does.
	if err := os.Remove(base); err != nil {
		t.Fatal(err)
	}
	path, err := Dir(tool)
	if want := filepath.Join(base, tool); err != nil || path != want {
		t.Fatalf("Dir: %q, %v; want %q", path, err, want)
	}
	wantMode(t, base, 0o700)
	wantMode(t, path, 0o700)
	if err := os.Chmod(base, 0o777); err != nil {
		t.Fatal(err)
	}
	got, err := Dir(tool)
	wantRefusedDir(t, got, err, base, "other users can write to it")
}

func wantRefusedDir(t *testing.T, got string, err error, path, why string) {
	t.Helper()
	var refused *RefusedError
	if !errors.As(err, &refused) || got != "" || refused.Path != path || refused.Why != why ||
		err.Error() != fmt.Sprintf("won't use %s: %s. Remove it, or set XDG_RUNTIME_DIR.", path, why) {
		t.Errorf("Dir: %q, %v; want refusal of %q: %s", got, err, path, why)
	}
}

func TestDirRefusesUnsafeRuntimeEntries(t *testing.T) {
	for _, fixture := range []struct {
		name, why string
		setup     func(t *testing.T, path string)
	}{
		{"writable directory", "other users can write to it", func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o777); err != nil {
				t.Fatal(err)
			}
		}},
		{"symlink directory", "it isn't a directory", func(t *testing.T, path string) {
			if err := os.Symlink(t.TempDir(), path); err != nil {
				t.Fatal(err)
			}
		}},
		{"dangling symlink", "it isn't a directory", func(t *testing.T, path string) {
			if err := os.Symlink(path+"-missing", path); err != nil {
				t.Fatal(err)
			}
		}},
		{"file", "it isn't a directory", func(t *testing.T, path string) {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("XDG_RUNTIME_DIR", root)
			path := filepath.Join(root, "cast")
			fixture.setup(t, path)
			got, err := Dir("cast")
			wantRefusedDir(t, got, err, path, fixture.why)
		})
	}
}

func TestRuntimeOwnershipCheck(t *testing.T) {
	st, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !ownedBy(st, os.Getuid()) || ownedBy(st, os.Getuid()+1) {
		t.Fatalf("the ownership check doesn't distinguish uid %d from another uid", os.Getuid())
	}
}

func TestDirRefusesAnotherUsersFolder(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", root)
	path := filepath.Join(root, "cast")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(path, os.Getuid()+1, -1); err != nil {
		if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EINVAL) {
			t.Skip("changing a scratch directory to another owner needs permission to chown")
		}
		t.Fatal(err)
	}
	got, err := Dir("cast")
	wantRefusedDir(t, got, err, path, "another user owns it")
}

// A second Lock in the same process waits its turn: flock is per open file.
func TestLockWaitsItsTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	unlock, err := Lock(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the lock file: %v %v", st.Mode(), err)
	}
	if _, err := Lock(path, 0); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second Lock: %v", err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		unlock()
	}()
	start := time.Now()
	unlock2, err := Lock(path, 5*time.Second)
	if err != nil {
		t.Fatalf("once let go: %v", err)
	}
	unlock2()
	if waited := time.Since(start); waited < 150*time.Millisecond || waited > 2*time.Second {
		t.Errorf("waited %v", waited)
	}
	if _, err := Lock(filepath.Join(t.TempDir(), "no", "such", "dir", "x.lock"), 0); err == nil ||
		errors.Is(err, ErrBusy) {
		t.Errorf("a lock that can't be made: %v", err)
	}
}

// Where the temp folder is, for a Mac's Find, is looked up without writing there.
func TestLookingForTheTempFolderWritesNothing(t *testing.T) {
	dir := t.TempDir()
	before := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(dir, before, before); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", dir)
	if got := tempDir(mayWrite); got != dir {
		t.Errorf("tempDir() = %q", got)
	}
	if st, _ := os.Stat(dir); !st.ModTime().Equal(before) {
		t.Error("something was made in it")
	}
	if mayWrite(dir + "/none") {
		t.Error("a folder that isn't there will do")
	}
}

func TestFindMakesNothing(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", base)
	if dir, err := Find("cast"); dir != "" || err != nil {
		t.Errorf("none there: %q, %v", dir, err)
	}
	if left, _ := os.ReadDir(base); len(left) > 0 {
		t.Errorf("made %v", left)
	}
	want := base + "/cast"
	if err := os.Mkdir(want, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(want, 0o755); err != nil { // whatever the umask
		t.Fatal(err)
	}
	if dir, err := Find("cast"); dir != want || err != nil {
		t.Errorf("%q, %v", dir, err)
	}
	if st, _ := os.Stat(want); st.Mode().Perm() != 0o755 {
		t.Errorf("it's %v now", st.Mode())
	}
	if err := os.Chmod(want, 0o777); err != nil {
		t.Fatal(err)
	}
	var refused *RefusedError
	if _, err := Find("cast"); !errors.As(err, &refused) || refused.Why != "other users can write to it" {
		t.Errorf("%v", err)
	}
}
