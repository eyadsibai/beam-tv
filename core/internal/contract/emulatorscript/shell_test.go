//go:build linux || darwin

// Tests of the launchers' local command and process-handling paths. All device
// programs in these tests are fake, and the contract harness provides an isolated
// network for the entire suite.
package emulatorscript

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "emulator-stand-in" && len(os.Args) == 2 {
		seconds, err := strconv.Atoi(os.Args[1])
		if err != nil || seconds < 0 {
			os.Exit(2)
		}
		time.Sleep(time.Duration(seconds) * time.Second)
		os.Exit(0)
	}
	contract.Main(m, nil)
}

type shellResult struct {
	code     int
	out, err string
}

type shellFixture struct {
	t                            *testing.T
	root, dir, bin, script, bash string
	env                          map[string]string
}

func fixture(t *testing.T, script string) *shellFixture {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("needs bash")
	}
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	return &shellFixture{t: t, root: root, dir: dir, bin: bin, script: filepath.Join(root, "scripts", script), bash: bash, env: map[string]string{
		"HOME": dir, "TMPDIR": dir, "PATH": bin + string(os.PathListSeparator) + os.Getenv("PATH"), "BEAM_NO_DISCOVERY": "1", "LANG": "C",
	}}
}

func (f *shellFixture) write(path, body string, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *shellFixture) fake(path, body string) {
	f.t.Helper()
	f.write(path, "#!"+f.bash+"\n"+body+"\n", 0o700)
}

func (f *shellFixture) read(path string) string {
	f.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *shellFixture) absent(path string) {
	f.t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		f.t.Fatalf("expected %s absent: %v", path, err)
	}
}

func (f *shellFixture) run(args ...string) shellResult {
	f.t.Helper()
	return f.command(f.bash, append([]string{f.script}, args...)...)
}

func (f *shellFixture) source(body string) shellResult {
	f.t.Helper()
	return f.command(f.bash, "-c", "source \"$0\" >/dev/null\n"+body, f.script)
}

func (f *shellFixture) command(name string, args ...string) shellResult {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = f.root
	cmd.Env = make([]string, 0, len(f.env))
	for k, v := range f.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		f.t.Fatalf("command %s timed out: %s", name, stderr.String())
	}
	code := 0
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			f.t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	return shellResult{code, out.String(), stderr.String()}
}

func (r shellResult) success(t *testing.T) {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.code, r.out, r.err)
	}
}
func (r shellResult) failure(t *testing.T) {
	t.Helper()
	if r.code == 0 {
		t.Fatalf("unexpected success: stdout %q, stderr %q", r.out, r.err)
	}
}

func contains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("missing %q in %q", want, got)
	}
}
func excludes(t *testing.T, got, bad string) {
	t.Helper()
	if strings.Contains(got, bad) {
		t.Fatalf("unexpected %q in %q", bad, got)
	}
}

func linkTool(t *testing.T, bin, name string) {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("needs %s", name)
	}
	if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
		t.Fatal(err)
	}
}

// Record the stand-in's identity before cleaning it up. Only kill that PID
// while ps still reports the same executable and start time.
func (f *shellFixture) stopRecorded(pidfile string) {
	f.t.Helper()
	b, err := os.ReadFile(pidfile)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		f.t.Fatal(err)
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil || pid <= 1 {
		f.t.Fatal("invalid stand-in PID")
	}
	identity := func() string {
		out, _ := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "lstart=", "-o", "comm=").Output()
		return strings.TrimSpace(string(out))
	}
	comm, _ := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
	switch filepath.Base(strings.TrimSpace(string(comm))) {
	case "sleep", "emulator", "emulator-stand-in", "emulator-stand-":
	default:
		return
	}
	owned := func() bool {
		if runtime.GOOS != "linux" {
			return true
		}
		env, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
		return err == nil && slices.Contains(strings.Split(string(env), "\x00"), "HOME="+f.dir)
	}
	before := identity()
	if before == "" || !owned() {
		return
	}
	f.t.Cleanup(func() {
		process, err := os.FindProcess(pid)
		if err != nil {
			return
		}
		defer process.Release()
		if identity() == before && owned() {
			if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
				f.t.Errorf("cannot stop stand-in: %v", err)
			}
		}
	})
}

func pathIn(dir string, elem ...string) string {
	return filepath.Join(append([]string{dir}, elem...)...)
}

func exact(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func number(t *testing.T, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("got %d, want %d", got, want)
	}
}
