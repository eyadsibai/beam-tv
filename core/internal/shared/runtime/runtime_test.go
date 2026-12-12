package runtime

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// pyAdapterLock runs cectv's own adapter_lock (imported as tests/test_cectv.py imports
// it): "hold" takes it and keeps it until stdin ends; "try" waits 0.3 s for it and says
// whether it got it.
const pyAdapterLock = `
import importlib.util, sys
from importlib.machinery import SourceFileLoader
spec = importlib.util.spec_from_loader("cectv", SourceFileLoader("cectv", sys.argv[1]))
cectv = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cectv)
if sys.argv[2] == "hold":
    with cectv.adapter_lock(wait=0):
        print("held", flush=True)
        sys.stdin.read()
else:
    try:
        with cectv.adapter_lock(wait=0.3):
            print("got it")
    except cectv.Busy as e:
        print(e)
`

// Lock on Dir("cectv")/adapter.lock and cectv's adapter_lock exclude each other, both ways.
func TestLockExcludesCectvs(t *testing.T) {
	exe, share := python(t)
	cectv := filepath.Join(share, "..", "..", "bin", "cectv")
	if _, err := os.Stat(cectv); err != nil {
		t.Skip("cectv isn't beside this source")
	}
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	dir, err := Dir("cectv")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "adapter.lock")
	hold := exec.Command(exe, "-I", "-B", "-c", pyAdapterLock, cectv, "hold")
	in, err := hold.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := hold.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := hold.Start(); err != nil {
		t.Fatal(err)
	}
	defer hold.Process.Kill()
	if line, _ := bufio.NewReader(out).ReadString('\n'); line != "held\n" {
		t.Fatalf("cectv: %q", line)
	}
	start := time.Now()
	if _, err := Lock(path, 300*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("Lock while cectv's is held: %v", err)
	}
	if waited := time.Since(start); waited < 300*time.Millisecond || waited > 3*time.Second {
		t.Errorf("waited %v, not about 0.3 s", waited)
	}
	in.Close()
	io.Copy(io.Discard, out)
	hold.Wait()
	unlock, err := Lock(path, time.Second)
	if err != nil {
		t.Fatalf("Lock once cectv's is let go: %v", err)
	}
	try := func() string {
		b, err := exec.Command(exe, "-I", "-B", "-c", pyAdapterLock, cectv, "try").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	if got := try(); got != "the adapter is busy (another Beam command is using it); try again" {
		t.Errorf("cectv's lock while Go's is held: %s", got)
	}
	unlock()
	if got := try(); got != "got it" {
		t.Errorf("cectv's lock once Go's is let go: %s", got)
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
