//go:build linux || darwin

package contract

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// tools are this computer's programs that a home's PATH has: they read and write files and
// text, no more. Anything else a test needs there is a stand-in (Stub, Install).
var tools = []string{"awk", "bash", "cat", "chmod", "cmp", "column", "comm", "cp", "cut", "date", "dirname", "env",
	"find", "grep", "head", "jq", "ln", "ls", "mkdir", "mktemp", "mv", "readlink", "rm", "rmdir", "sed", "seq", "sh",
	"sleep", "sort", "stat", "tail", "timeout", "touch", "tr", "uname", "uniq", "wc"}

// gone are Beam's tools that beam replaced: a test in which anything runs one fails.
var gone = []string{"androidtv", "cectv", "lgtv", "samsungtv"}

// Home is a scratch home with beam installed in it, for one test. Nothing of yours is in
// it, and nothing but plain tools and the test's stand-ins is on its PATH.
type Home struct {
	Dir   string // $HOME
	t     testing.TB
	env   map[string]string
	input string
	runs  *runs
}

var homes atomic.Int64

// New is a home for this test, with no TV set up. It goes when the test ends, which fails
// if something run in it is still running.
func New(t testing.TB) *Home {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		_, err := exec.LookPath(tool)
		Need(t, err == nil, "beam needs "+tool)
	}
	beam, err := beamBinary()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(run.root, "h"+strconv.FormatInt(homes.Add(1), 10)) // short: a Unix socket's path has a limit
	h := &Home{Dir: dir, t: t, runs: &runs{}}
	h.env = map[string]string{
		"HOME": dir, "PATH": h.Path("bin"), "TMPDIR": h.Path("tmp"), "LANG": "C.UTF-8",
		"XDG_CONFIG_HOME": h.Path("config"), "XDG_STATE_HOME": h.Path("state"), "XDG_DATA_HOME": h.Path("share"),
		"XDG_CACHE_HOME": h.Path("cache"), "XDG_RUNTIME_DIR": h.Path("run"),
		"BEAM_NO_DISCOVERY": "1",
		// A remote drops a key that's a second old (keypress): never here, where a loaded computer may
		// take that long, but in the tests of that (contract/latekeys)
		"BEAM_TEST_KEY_WAIT": "3600",
		// The stand-ins are this test binary: built with -race, each run would wait a second as
		// it ends (GORACE's atexit_sleep_ms), and a test that runs adb ten times, ten seconds
		"GORACE": "atexit_sleep_ms=0",
		// Nobody is at these: no desktop session, and no web
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=" + h.Path("run/bus"), "DBUS_SYSTEM_BUS_ADDRESS": "unix:path=" + h.Path("run/bus"),
		"http_proxy": deadProxy, "https_proxy": deadProxy, "HTTP_PROXY": deadProxy, "HTTPS_PROXY": deadProxy,
	}
	// An upgraded install: its folders have the old name (contract/renamed has the new one's)
	for _, d := range []string{"bin", "tmp", "run", "config/beam", "state/beam", "cache/beam", "install/bin"} {
		h.must(os.MkdirAll(h.Path(d), 0o700))
	}
	t.Cleanup(func() {
		if err := removeAll(dir); err != nil {
			t.Errorf("the test's home isn't removed: %v", err)
		}
	})
	t.Cleanup(h.check)

	h.must(installBeam(beam, h.Path("install/bin/beam")))
	for _, name := range []string{"beam", "rimokon", "cast", "dlna", "tv-screen"} {
		if name != "beam" {
			h.must(os.Symlink("beam", h.Path("install/bin", name)))
		}
		h.must(os.Symlink(h.Path("install/bin", name), h.Path("bin", name)))
	}
	for _, tool := range tools {
		if path, err := exec.LookPath(tool); err == nil {
			h.must(os.Symlink(path, h.Path("bin", tool)))
		}
	}
	for _, tool := range gone {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("gone-runs")+`'; exit 127`)
	}
	return h
}

// installBeam places the actual executable in the scratch installation. In particular
// its executable path resolves in the home, so child commands and server upgrades use
// this installation. A packaged executable may be on another filesystem.
func installBeam(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return copyBeam(src, dst)
}

func copyBeam(src, dst string) error {
	// O_NONBLOCK prevents a malformed packaged artifact (a FIFO called beam)
	// from hanging the suite before it can report the bad file.
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode()&0o111 == 0 {
		return fmt.Errorf("%s must be a regular executable file (mode %s)", src, st.Mode())
	}
	if _, err := exec.LookPath(src); err != nil {
		return fmt.Errorf("%s must be executable: %w", src, err)
	}
	var header [2]byte
	if n, _ := in.ReadAt(header[:], 0); n == len(header) && string(header[:]) == "#!" {
		return fmt.Errorf("%s must be the actual beam executable, not a wrapper", src)
	}
	// Keep the copy under ForkLock for the same reason as writeFile.
	syscall.ForkLock.Lock()
	defer syscall.ForkLock.Unlock()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close(), os.Chmod(dst, 0o755))
}

// check is what holds after every test.
func (h *Home) check() {
	if left := stopAll(h.Dir, 3*time.Second); len(left) > 0 {
		h.t.Errorf("left running: %s", strings.Join(left, "; "))
	}
	if b, err := os.ReadFile(h.Path("gone-runs")); err == nil {
		h.t.Errorf("ran a tool that's gone: %s", b)
	}
	if b, err := os.ReadFile(h.Path("forbidden-runs")); err == nil {
		h.t.Errorf("ran forbidden tools:\n%s", b)
	} else if !errors.Is(err, os.ErrNotExist) {
		h.t.Errorf("checking forbidden tools: %v", err)
	}
}

// Path is a path in the home.
func (h *Home) Path(elem ...string) string {
	return filepath.Join(append([]string{h.Dir}, elem...)...)
}

// ConfigTOML writes a native configuration fixture, including intentionally
// invalid TOML for the refusal tests.
func (h *Home) ConfigTOML(text string) {
	h.t.Helper()
	h.File("config/beam/config.toml", text, 0o600)
}

// Stub puts a program on the PATH: a shell script.
func (h *Home) Stub(name, script string) {
	h.t.Helper()
	h.File(filepath.Join("bin", name), "#!/bin/sh\n"+script+"\n", 0o755)
}

// ForbidTools puts recording, failing stand-ins on the PATH for tools this test must
// never run. Cleanup fails even if Beam ignores the tool's error. Tests that require
// a tool to be absent can leave it off PATH; Stub and Install can explicitly replace
// a forbidden tool when a test needs it.
func (h *Home) ForbidTools(names ...string) {
	h.t.Helper()
	for _, name := range names {
		h.Stub(name, `printf '%s\n' "${0##*/}" >>"$HOME/forbidden-runs"; exit 99`)
	}
}

// Install puts one of the suite's Programs on the PATH.
func (h *Home) Install(name string) {
	h.t.Helper()
	if run.programs[name] == nil {
		h.t.Fatalf("%s isn't one of the Programs Main was given", name)
	}
	os.Remove(h.Path("bin", name))
	h.must(os.Symlink(run.self, h.Path("bin", name)))
}

// With is the home with these variables set too ("NAME=value"), for the runs made through
// it. It's the same folder: a Config or a Stub made through either is there for both.
func (h *Home) With(env ...string) *Home {
	with := *h
	with.env = maps.Clone(h.env)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		with.env[k] = v
	}
	return &with
}

// Without is the home with these variables unset, for the runs made through it: what a run
// over ssh hasn't got, say.
func (h *Home) Without(names ...string) *Home {
	without := *h
	without.env = maps.Clone(h.env)
	for _, name := range names {
		delete(without.env, name)
	}
	return &without
}

// Before is the home as a Beam from before the rename has it: it only knows its folders by the
// old name, whatever is there under the new one. (Its own XDG folders each hold only `beam`, a
// link to the home's.)
func (h *Home) Before() *Home {
	h.t.Helper()
	var env []string
	for _, d := range []struct{ name, base string }{{"XDG_CONFIG_HOME", "config"}, {"XDG_STATE_HOME", "state"}, {"XDG_CACHE_HOME", "cache"}} {
		h.must(os.MkdirAll(h.Path("before", d.base), 0o700))
		h.must(os.Symlink(h.Path(d.base, "beam"), h.Path("before", d.base, "beam")))
		env = append(env, d.name+"="+h.Path("before", d.base))
	}
	return h.With(env...)
}

// Input is the home with this as what Beam's runs read on stdin (nothing, otherwise).
func (h *Home) Input(text string) *Home {
	with := *h
	with.input = text
	return &with
}

// Beam runs beam with these arguments to its end.
func (h *Home) Beam(args ...string) *Result {
	h.t.Helper()
	p := h.Start(args...)
	p.Write(h.input)
	p.CloseInput()
	return p.Wait()
}

// Until waits for cond, up to 20 s: what says what for, if it never comes.
func (h *Home) Until(what string, cond func() bool) {
	h.t.Helper()
	h.Within(20*time.Second, what, cond)
}

// Within is Until for what must come sooner.
func (h *Home) Within(limit time.Duration, what string, cond func() bool) {
	h.t.Helper()
	if !wait(limit, cond) {
		h.t.Fatalf("waited %v for %s%s", limit, what, h.runs.said())
	}
}

// Result is how a run ended.
type Result struct {
	Code     int // the exit code; -N when signal N ended it
	Out, Err string
	t        testing.TB
	what     string // the command, for what a failed check says
}

// Want fails the test unless the run ended with this exit code and printed exactly this. The test
// goes on: Did is for a run that what follows needs.
func (r *Result) Want(code int, out, err string) {
	r.t.Helper()
	if r.Code != code || r.Out != out || r.Err != err {
		r.t.Errorf("%s:\n got exit %d, stdout %q\n          stderr %q\nwant exit %d, stdout %q\n          stderr %q",
			r.what, r.Code, r.Out, r.Err, code, out, err)
	}
}

// Did is Want(0, out, err) for a step that the rest of the test needs, before a wait for what it
// does above all: if it failed, the test ends here, and doesn't wait for what isn't coming. If only
// its words are others, the test goes on.
func (r *Result) Did(out, err string) {
	r.t.Helper()
	r.Want(0, out, err)
	r.endIfFailed()
}

// DidMatch is Did with a pattern for each output, as WantMatch has.
func (r *Result) DidMatch(out, err string) {
	r.t.Helper()
	r.WantMatch(0, out, err)
	r.endIfFailed()
}

func (r *Result) endIfFailed() {
	if r.Code != 0 {
		r.t.FailNow()
	}
}

// WantMatch is Want for text that isn't the same everywhere (an OS's error, a path): a
// pattern for all of stdout and one for all of stderr.
func (r *Result) WantMatch(code int, out, err string) {
	r.t.Helper()
	if r.Code != code || !matches(out, r.Out) || !matches(err, r.Err) {
		r.t.Errorf("%s:\n got exit %d, stdout %q\n          stderr %q\nwant exit %d, stdout like %s\n          stderr like %s",
			r.what, r.Code, r.Out, r.Err, code, out, err)
	}
}

func matches(pattern, text string) bool {
	return regexp.MustCompile(`\A(?:` + pattern + `)\z`).MatchString(text)
}

// Golden is testdata/<name>, for a long output to compare with Want.
func Golden(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wait(limit time.Duration, cond func() bool) bool {
	for end := time.Now().Add(limit); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

func (h *Home) must(err error) {
	if err != nil {
		h.t.Helper()
		h.t.Fatal(err)
	}
}

// File makes a file in the home, in place of what was there, with this mode whatever the
// umask (under 077 a key meant to be readable by its group would be 0600). (Don't write to
// one with os.WriteFile: what Install or New put there is a link to a real program.)
func (h *Home) File(name, text string, mode os.FileMode) {
	h.t.Helper()
	if err := os.Remove(h.Path(name)); err != nil && !os.IsNotExist(err) {
		h.t.Fatal(err)
	}
	h.must(writeFile(h.Path(name), []byte(text), mode))
	h.must(os.Chmod(h.Path(name), mode))
}

// writeFile is os.WriteFile, but a program is written under syscall.ForkLock, from open to
// close: a child forked meanwhile (os/exec takes the lock to read around a fork) would hold
// the file open for writing until it execs, and running the program then fails with "text
// file busy" (golang/go#22315, #393).
func writeFile(path string, data []byte, mode os.FileMode) error {
	if mode&0o111 != 0 {
		syscall.ForkLock.Lock()
		defer syscall.ForkLock.Unlock()
	}
	return os.WriteFile(path, data, mode)
}
