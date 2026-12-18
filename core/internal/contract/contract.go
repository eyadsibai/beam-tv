//go:build linux || darwin

// Package contract runs the real beam as a user has it, from outside, for the contract
// tests: the launcher (.local/bin/beam) installed in a scratch home with beam-core beside
// it, and a check of what the caller sees: the exit code, stdout and stderr byte for byte,
// and what the TV got. A suite is a folder here (cec/ is the one to copy):
//
//	func TestMain(m *testing.M) { contract.Main(m, nil) }
//
//	func TestAdapters_Usage(t *testing.T) {
//		t.Parallel()
//		h := contract.New(t)
//		h.Beam("adapters", "x").Want(2, "", "beam: usage: beam adapters [--json]\n")
//	}
//
// The same tests run against either beam, so a suite can be written, and pass, before the
// command it's for is rewritten:
//
//	BEAM_IMPL=go (the default)  beam hands the command to beam-core where it can
//	BEAM_IMPL=python            the bash beam and its Python tools do it (BEAM_NO_CORE=1)
//
// beam-core is built once a run from this tree, as the releases are (CGO_ENABLED=0);
// BEAM_CORE=/path/to/beam-core tests another (with go test -count=1). What a test needs and this machine lacks
// skips it, or fails it under BEAM_CONTRACT_STRICT=1 (CI).
//
// Nothing a test runs can reach you or your TVs: see namespace.go and seal.go. Nothing
// it starts outlives the run, however that ends: see watchdog.go. The one suite that turns
// Beam's searches of the network on (discover) runs them in a lab of its own: see lab.go.
package contract

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// Programs are the stand-ins a suite's homes can have on their PATH (Home.Install): by
// name, what each does with its arguments, and its exit code. It runs as a process of its
// own: the test binary again, under that name.
type Programs map[string]func(args []string) int

// The run: what Main finds out before any test.
var run struct {
	root     string   // this run's folder: every home is in it, and it goes when the run ends
	repo     string   // the checkout
	self     string   // this test binary
	hostEnv  []string // the environment the run was started with, for go build alone
	programs Programs
	watchdog *watchdog
}

// Main is a suite's TestMain.
func Main(m *testing.M, programs Programs) {
	name := filepath.Base(os.Args[0])
	if p, ok := programs[name]; ok {
		os.Exit(p(os.Args[1:]))
	}
	if name == leaderName {
		os.Exit(lead(os.Args[1:]))
	}
	if name == answersName {
		os.Exit(onATerminal(os.Args[1:]))
	}
	if name == labName {
		os.Exit(lab(os.Args[1:]))
	}
	if name == watchdogName {
		watch(os.Args[1], os.Stdin)
		os.Exit(0)
	}
	if code, ran := runInNamespace(); ran {
		os.Exit(code)
	}
	flag.Parse()
	err := mayBeCached(flag.CommandLine, os.Getenv("BEAM_CORE"))
	if err == nil {
		err = setUp(programs)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "contract:", err)
		os.Exit(1)
	}
	setAtOnce(flag.CommandLine, os.Getenv("CI") != "")
	code := m.Run()
	run.watchdog.end()
	os.Exit(code)
}

// shortTemp is where the run's folder goes: the system's temporary folder, or /tmp when that
// is long (macOS's: /var/folders/xx/<30 characters>/T), as a Unix socket's path in a home
// has a limit (104 bytes on macOS) and beam makes some (beam peek's mpv) in TMPDIR.
func shortTemp() string {
	dir := os.TempDir()
	if len(dir) > 20 && syscall.Access("/tmp", 2 /* W_OK */) == nil {
		return "/tmp"
	}
	return dir
}

func setUp(programs Programs) (err error) {
	if impl := os.Getenv("BEAM_IMPL"); impl != "" && impl != "go" && impl != "python" {
		return fmt.Errorf("BEAM_IMPL must be go or python, not %q", impl)
	}
	run.programs, run.hostEnv = programs, os.Environ()
	if run.self, err = os.Executable(); err != nil {
		return err
	}
	if run.self, err = filepath.EvalSymlinks(run.self); err != nil {
		return err
	}
	if run.repo, err = findRepo(); err != nil {
		return err
	}
	if run.root, err = os.MkdirTemp(shortTemp(), "beam-contract-"); err != nil {
		return err
	}
	if run.root, err = filepath.EvalSymlinks(run.root); err != nil { // macOS: /var is a link
		return err
	}
	if run.watchdog, err = startWatchdog(run.root); err != nil {
		os.RemoveAll(run.root)
		return err
	}
	// The tests' own code is kept from your settings too, and puts its files in the run's folder
	for _, kv := range run.hostEnv {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "XDG_") || strings.HasPrefix(k, "DBUS_") || strings.HasSuffix(k, "_HOST") {
			os.Unsetenv(k)
		}
	}
	for k, v := range map[string]string{"HOME": filepath.Join(run.root, "nobody"), "TMPDIR": run.root, "BEAM_NO_DISCOVERY": "1"} {
		os.Setenv(k, v)
	}
	// A run started in the background has SIGINT ignored, and what it starts would ignore it too.
	// Caught here, a signal has its usual effect on them.
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGHUP} {
		if signal.Ignored(s) {
			signal.Notify(make(chan os.Signal, 1), s)
		}
	}
	return nil
}

// setAtOnce sets how many tests run side by side, unless go test was given -parallel. On CI
// it's at least 16: they mostly wait (for a TV that doesn't answer, say), and go test's own
// default, a test a CPU, has a small machine wait for them one after another. Elsewhere it's
// 4, as it's somebody's computer, and they're using it.
func setAtOnce(flags *flag.FlagSet, ci bool) {
	given := false
	flags.Visit(func(f *flag.Flag) { given = given || f.Name == "test.parallel" })
	if given {
		return
	}
	n := 4
	if ci {
		n = max(16, runtime.GOMAXPROCS(0))
	}
	flags.Set("test.parallel", strconv.Itoa(n))
}

// findRepo is the checkout: the tests run in their package's folder.
func findRepo() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for d := dir; d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "core", "go.mod")); err == nil {
			return d, nil
		}
	}
	return "", fmt.Errorf("%s isn't in a checkout of Beam", dir)
}

// trackInputs looks at every file the tests run but don't import: beam, its Python tools
// and beam-core's source. go test reuses a passed result ("cached") while the files the
// test looked at are unchanged, so without this a changed beam would still "pass". It
// counts only files looked at once the tests have begun (so not in Main), and only names
// under core/: hence core/../.local.
func trackInputs() error {
	core := filepath.Join(run.repo, "core")
	for _, dir := range []string{core, core + "/../.local/bin", core + "/../.local/share/beam"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if _, rest, up := strings.Cut(path, "/.local/"); up {
				path = core + "/../.local/" + rest
			}
			os.Stat(path)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// mayBeCached is an error when go test would reuse this run's result for another beam-core:
// one outside core/ isn't among the files it looks at again (trackInputs), so its result
// would stay "ok (cached)" whatever becomes of the file. go test asks for a list of those
// files (-test.testlogfile) when it means to keep the result, which -count=1 stops.
func mayBeCached(flags *flag.FlagSet, core string) error {
	if list := flags.Lookup("test.testlogfile"); core == "" || list == nil || list.Value.String() == "" {
		return nil
	}
	return errors.New("with BEAM_CORE, run go test with -count=1: it would go on saying ok (cached) for another beam-core there")
}

// InGo is whether the run tests the Go beam (BEAM_IMPL=go, the default).
func InGo() bool { return os.Getenv("BEAM_IMPL") != "python" }

// Need skips the test unless ok, or fails it under BEAM_CONTRACT_STRICT=1.
func Need(t testing.TB, ok bool, why string) {
	t.Helper()
	if ok {
		return
	}
	if os.Getenv("BEAM_CONTRACT_STRICT") != "" {
		t.Fatalf("%s (BEAM_CONTRACT_STRICT is set)", why)
	}
	t.Skip(why)
}

// beamCore is the beam-core to test: $BEAM_CORE, or this tree's, built once.
var beamCore = sync.OnceValues(func() (string, error) {
	if err := trackInputs(); err != nil {
		return "", err
	}
	if path := os.Getenv("BEAM_CORE"); path != "" {
		if !filepath.IsAbs(path) || filepath.Base(path) != "beam-core" {
			return "", fmt.Errorf("BEAM_CORE=%s: it must be a whole path to a file called beam-core (it picks its tool by its name)", path)
		}
		_, err := os.Stat(path)
		return path, err
	}
	out := filepath.Join(run.root, "beam-core")
	cmd := exec.Command("go", "build", "-o", out, "./cmd/beam-core")
	cmd.Dir = filepath.Join(run.repo, "core")
	// Not a packager's GOFLAGS: -linkmode=external (the AUR's) needs cgo
	cmd.Env = append(run.hostEnv, "CGO_ENABLED=0", "GOFLAGS=-mod=readonly", "GOPROXY=off")
	if msg, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("building beam-core: %v\n%s", err, msg)
	}
	return out, nil
})

// Alone runs this suite again, as a run of its own, with only the tests whose names match
// pattern, and this run's beam-core: for what a test must know has passed even when go test
// was told to leave it out. env is added to the run's. said is what the run said, when it failed.
func Alone(pattern string, env ...string) (said string, err error) {
	core, err := beamCore()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(run.self, "-test.run="+pattern, "-test.count=1", "-test.timeout=10m")
	cmd.Env = append(append(os.Environ(), "BEAM_CORE="+core), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), err
	}
	return "", nil
}

// Repo is a path in the checkout, for a test that compares beam with another of its files.
func Repo(elem ...string) string {
	return filepath.Join(append([]string{run.repo}, elem...)...)
}
