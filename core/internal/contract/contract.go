//go:build linux || darwin

// Package contract runs the real beam as a user has it, from outside, for the contract
// tests: the Go program installed as beam in a scratch home, with its compatibility links,
// and a check of what the caller sees: the exit code, stdout and stderr byte for byte,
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
// beam is built once a run from this tree, as the releases are (CGO_ENABLED=0);
// RIMOKON_BIN=/path/to/beam tests another (with go test -count=1). What a test needs and this machine lacks
// skips it, or fails it under RIMOKON_CONTRACT_STRICT=1 (CI).
//
// Nothing a test runs can reach you or your TVs: see namespace.go and seal.go. Nothing
// it starts outlives the run, however that ends: see watchdog.go. Tests of discovery run
// inside a private lab (lab.go) or the verified external emulator network (emulator_network.go).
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

	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

// Programs are the stand-ins a suite's homes can have on their PATH (Home.Install): by
// name, what each does with its arguments, and its exit code. It runs as a process of its
// own: the test binary again, under that name.
type Programs map[string]func(args []string) int

// The run: what Main finds out before any test.
var run struct {
	ownNetwork bool     // the Linux namespace set up by runInNamespace
	nixDarwin  bool     // the verified local-only Darwin Nix DLNA sandbox
	root       string   // this run's folder: every home is in it, and it goes when the run ends
	repo       string   // the checkout
	self       string   // this test binary
	hostEnv    []string // the environment the run was started with, for go build alone
	programs   Programs
	watchdog   *watchdog
}

// Main is a suite's TestMain.
func Main(m *testing.M, programs Programs) { main(m, programs, false) }

func main(m *testing.M, programs Programs, external bool) {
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
	testguard.RefuseOldName()
	if err := os.Setenv("BEAM_NO_DISCOVERY", "1"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if external {
		if os.Getenv("RIMOKON_LIVINGROOM") != "1" {
			flag.Parse()
			os.Exit(m.Run())
		}
		if err := CheckEmulatorNetwork(); err != nil {
			fmt.Fprintln(os.Stderr, "contract: emulator network:", err)
			os.Exit(1)
		}
		emulatorMode = true
	} else if code, ran := runInNamespace(); ran {
		os.Exit(code)
	}
	flag.Parse()
	err := mayBeCached(flag.CommandLine, os.Getenv("RIMOKON_BIN"))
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
	if !run.nixDarwin && len(dir) > 20 && syscall.Access("/tmp", 2 /* W_OK */) == nil {
		return "/tmp"
	}
	return dir
}

func setUp(programs Programs) (err error) {
	if impl := os.Getenv("BEAM_IMPL"); impl != "" && impl != "go" {
		return fmt.Errorf("the contract suite now tests Go beam only: BEAM_IMPL=%q", impl)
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

// trackInputs looks at every file of beam's source. go test reuses a passed result ("cached") while the files the
// test looked at are unchanged, so without this a changed beam would still "pass". It
// counts only files looked at once the tests have begun (so not in Main), and only names
// under core/.
func trackInputs() error {
	return filepath.WalkDir(filepath.Join(run.repo, "core"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		_, err = os.Stat(path)
		return err
	})
}

// mayBeCached is an error when go test would reuse this run's result for another beam:
// one outside core/ isn't among the files it looks at again (trackInputs), so its result
// would stay "ok (cached)" whatever becomes of the file. go test asks for a list of those
// files (-test.testlogfile) when it means to keep the result, which -count=1 stops.
func mayBeCached(flags *flag.FlagSet, beam string) error {
	if list := flags.Lookup("test.testlogfile"); beam == "" || list == nil || list.Value.String() == "" {
		return nil
	}
	return errors.New("with RIMOKON_BIN, run go test with -count=1: it would go on saying ok (cached) for another beam there")
}

// Need skips the test unless ok, or fails it under RIMOKON_CONTRACT_STRICT=1.
func Need(t testing.TB, ok bool, why string) {
	t.Helper()
	if ok {
		return
	}
	if os.Getenv("RIMOKON_CONTRACT_STRICT") != "" {
		t.Fatalf("%s (RIMOKON_CONTRACT_STRICT is set)", why)
	}
	t.Skip(why)
}

// beamBinary is the beam to test: $RIMOKON_BIN, or this tree's, built once.
var beamBinary = sync.OnceValues(func() (string, error) {
	if err := trackInputs(); err != nil {
		return "", err
	}
	if path := os.Getenv("RIMOKON_BIN"); path != "" {
		if !filepath.IsAbs(path) || !naming.IsCommand(filepath.Base(path)) {
			return "", fmt.Errorf("RIMOKON_BIN=%s: it must be a whole path to a file called beam or rimokon (it picks its command by its name)", path)
		}
		// Never put a hard link to a user's packaged artifact in a scratch
		// installation; the tests may replace binaries during a simulated upgrade.
		out := filepath.Join(run.root, "beam")
		return out, copyBeam(path, out)
	}
	out := filepath.Join(run.root, "beam")
	cmd := exec.Command("go", "build", "-o", out, "./cmd/rimokon")
	cmd.Dir = filepath.Join(run.repo, "core")
	// Not a packager's GOFLAGS: -linkmode=external (the AUR's) needs cgo
	cmd.Env = append(run.hostEnv, "CGO_ENABLED=0", "GOFLAGS=-mod=vendor", "GOPROXY=off")
	if msg, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("building beam: %v\n%s", err, msg)
	}
	return out, nil
})

// Alone runs this suite again, as a run of its own, with only the tests whose names match
// pattern, and this run's beam: for what a test must know has passed even when go test
// was told to leave it out. env is added to the run's. said is what the run said, when it failed.
func Alone(pattern string, env ...string) (said string, err error) {
	beam, err := beamBinary()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(run.self, "-test.run="+pattern, "-test.count=1", "-test.timeout=10m")
	cmd.Env = append(append(os.Environ(), "RIMOKON_BIN="+beam), env...)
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
