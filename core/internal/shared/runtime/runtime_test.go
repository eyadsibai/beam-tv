package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

// python is python3 and Beam's share/beam (tvcommon.py), or a skip (a failure under
// BEAM_CONTRACT_STRICT) when either isn't here.
func python(t *testing.T) (exe, share string) {
	t.Helper()
	exe, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("BEAM_CONTRACT_STRICT") != "" {
			t.Fatal("python3 isn't here to compare with tvcommon.py")
		}
		t.Skip("python3 isn't here to compare with tvcommon.py")
	}
	share, err = filepath.Abs(filepath.Join("..", "..", "..", "..", ".local", "share", "beam"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(share, "tvcommon.py")); err != nil {
		t.Skip("tvcommon.py isn't beside this source (core/ alone)")
	}
	return exe, share
}

// What runtime_dir gave: the folder and its mode, or why it refused one.
type result struct {
	Path    string `json:"path,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Refused string `json:"refused,omitempty"`
}

const pyRuntimeDir = `
import json, os, sys
sys.path.insert(0, sys.argv[1])
import tvcommon
try:
    p = tvcommon.runtime_dir(sys.argv[2])
    out = {"path": p, "mode": oct(os.lstat(p).st_mode & 0o777)}
except SystemExit as e:
    out = {"refused": str(e.code).partition(": ")[2]}
print(json.dumps(out))
`

func goRuntimeDir(name string) result {
	p, err := Dir(name)
	var refused *RefusedError
	switch {
	case errors.As(err, &refused):
		return result{Refused: err.Error()}
	case err != nil:
		return result{Refused: "error: " + err.Error()}
	}
	st, err := os.Lstat(p)
	if err != nil {
		return result{Refused: "error: " + err.Error()}
	}
	return result{Path: p, Mode: "0o" + strconv.FormatUint(uint64(st.Mode().Perm()), 8)}
}

// Dir makes, finds and refuses the folders tvcommon.runtime_dir does, and names them the
// same, with XDG_RUNTIME_DIR and without (/tmp/<name>-<uid>).
func TestDirSameAsTvcommon(t *testing.T) {
	exe, share := python(t)
	uid := strconv.Itoa(os.Getuid())
	for _, c := range []struct {
		name  string
		xdg   string // "" for none: /tmp/<name>-<uid>
		slash bool   // XDG_RUNTIME_DIR ends with a /
		setup func(dir string)
	}{
		{name: "new", xdg: "run"},
		{name: "trailing slash", xdg: "run", slash: true},
		{name: "readable by others", xdg: "run", setup: func(d string) { os.MkdirAll(d, 0o755); os.Chmod(d, 0o755) }},
		{name: "writable by others", xdg: "run", setup: func(d string) { os.MkdirAll(d, 0o777); os.Chmod(d, 0o777) }},
		{name: "a file", xdg: "run", setup: func(d string) { os.WriteFile(d, nil, 0o600) }},
		{name: "a symlink", xdg: "run", setup: func(d string) {
			os.Mkdir(d+"-real", 0o700)
			os.Symlink(d+"-real", d)
		}},
		{name: "a dangling symlink", xdg: "run", setup: func(d string) { os.Symlink(d+"-nowhere", d) }},
		{name: "no XDG_RUNTIME_DIR"},
		{name: "no XDG_RUNTIME_DIR, its /tmp folder writable by others", setup: func(d string) {
			os.MkdirAll(filepath.Dir(d), 0o777)
			os.Chmod(filepath.Dir(d), 0o777)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tool := fmt.Sprintf("beam-rt-test-%d-%d", os.Getpid(), time.Now().UnixNano())
			run := func(impl string) result {
				root := t.TempDir()
				base := ""
				if c.xdg != "" {
					base = filepath.Join(root, c.xdg)
					os.MkdirAll(base, 0o700)
					if c.slash {
						base += "/"
					}
				}
				t.Setenv("XDG_RUNTIME_DIR", base)
				tmpDir := "/tmp/" + tool + "-" + uid
				defer os.RemoveAll(tmpDir)
				dir := filepath.Join(tmpDir, tool)
				if base != "" {
					dir = filepath.Join(base, tool)
				}
				if c.setup != nil {
					c.setup(dir)
				}
				defer os.RemoveAll(dir + "-real")
				var r result
				if impl == "go" { // Go's Dir alone: it mustn't have made or mended the folder tvcommon looks at
					r = goRuntimeDir(tool)
				} else {
					cmd := exec.Command(exe, "-I", "-B", "-c", pyRuntimeDir, share, tool)
					cmd.Env = os.Environ()
					if base == "" {
						cmd.Env = append(cmd.Env, "XDG_RUNTIME_DIR=")
					}
					out, err := cmd.Output()
					if err != nil {
						t.Fatalf("tvcommon.runtime_dir: %v", err)
					}
					if err := json.Unmarshal(out, &r); err != nil {
						t.Fatalf("%q: %v", out, err)
					}
				}
				r.Path = strings.Replace(r.Path, root, "<root>", 1)
				r.Refused = strings.Replace(r.Refused, root, "<root>", 1)
				return r
			}
			want, got := run("python"), run("go")
			if got != want {
				t.Errorf("Go %+v, tvcommon %+v", got, want)
			}
			if want.Path == "" && want.Refused == "" {
				t.Errorf("tvcommon said nothing: %+v", want)
			}
		})
	}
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
