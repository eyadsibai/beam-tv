package installer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const helperMode = "RIMOKON_INSTALLER_PROCESS_FIXTURE"

// The test executable doubles as a dummy tool. The actual installer adapter
// launches it with a deliberately supplied environment. No compiler, menu,
// restart command or installer shell is invoked by these tests.
func TestMain(m *testing.M) {
	if mode := os.Getenv(helperMode); mode != "" {
		os.Exit(processFixture(mode, os.Args[1:]))
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func processFixture(mode string, args []string) int {
	switch mode {
	case "report":
		cwd, _ := os.Getwd()
		input, _ := io.ReadAll(os.Stdin)
		_ = json.NewEncoder(os.Stdout).Encode(map[string]string{
			"cwd": cwd, "pwd": os.Getenv("PWD"), "home": os.Getenv("HOME"), "path": os.Getenv("PATH"),
			"test": os.Getenv("RIMOKON_INSTALLER_TEST_VALUE"), "ambient": os.Getenv("RIMOKON_INSTALLER_AMBIENT"), "input": string(input),
		})
		fmt.Fprint(os.Stderr, "dummy diagnostic")
		return 0
	case "exit":
		return 7
	case "signal":
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		time.Sleep(time.Second)
		return 99
	case "marker":
		_ = os.WriteFile(os.Getenv("RIMOKON_INSTALLER_RECEIPT"), []byte("ran"), 0o600)
		return 0
	case "build":
		if len(args) != 5 || args[0] != "build" || args[1] != "-trimpath" || args[2] != "-o" || args[4] != "./cmd/rimokon" || os.Getenv("BEAM_NO_DISCOVERY") != "1" {
			return 64
		}
		cwd, _ := os.Getwd()
		if err := os.WriteFile(os.Getenv("RIMOKON_INSTALLER_RECEIPT"), []byte(cwd+"\n"+os.Getenv("PWD")+"\n"+os.Getenv("HOME")+"\n"), 0o600); err != nil {
			return 65
		}
		body := []byte("dummy rimokon\n")
		if os.Getenv("RIMOKON_INSTALLER_DUMMY_NATIVE") == "1" {
			self, err := os.Executable()
			if err != nil {
				return 66
			}
			body, err = os.ReadFile(self)
			if err != nil {
				return 66
			}
		}
		if err := os.WriteFile(args[3], body, 0o755); err != nil {
			return 66
		}
		if os.Getenv("RIMOKON_INSTALLER_BAD_BUILD") == "1" {
			fmt.Fprintln(os.Stderr, "dummy build failed")
			return 7
		}
		return 0
	case "hosted-copy":
		if len(args) != 5 || args[0] != "build" || args[1] != "-trimpath" || args[2] != "-o" || args[4] != "./cmd/rimokon" || os.Getenv("BEAM_NO_DISCOVERY") != "1" {
			return 64
		}
		if err := copyFile(os.Getenv("RIMOKON_INSTALLER_HOSTED_ARTIFACT"), args[3]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 65
		}
		return 0
	case "native-entry":
		handled, code := Dispatch(context.Background(), args, os.Environ(), "", os.Stdin, os.Stdout, os.Stderr)
		if !handled {
			return 64
		}
		return code
	case "bootstrap-child":
		interrupts := make(chan os.Signal, 1)
		signal.Notify(interrupts, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		defer signal.Stop(interrupts)
		if err := os.WriteFile(os.Getenv("RIMOKON_INSTALLER_RECEIPT"), nil, 0o600); err != nil {
			return 64
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case sig := <-interrupts:
				if err := os.WriteFile(os.Getenv("RIMOKON_INSTALLER_CLEANED"), nil, 0o600); err != nil {
					return 65
				}
				if os.Getenv("RIMOKON_INSTALLER_EXIT_ZERO") == "1" {
					return 0
				}
				return 128 + int(sig.(syscall.Signal))
			default:
			}
			if _, err := os.Stat(os.Getenv("RIMOKON_INSTALLER_RELEASE")); err == nil {
				return 0
			}
			time.Sleep(10 * time.Millisecond)
		}
		return 66
	case "group-parent":
		executable, err := os.Executable()
		if err != nil {
			return 64
		}
		child := exec.Command(executable)
		child.Env = append(os.Environ(), helperMode+"=group-child")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			return 65
		}
		_ = child.Wait()
		return 0
	case "group-child":
		if err := os.WriteFile(os.Getenv("RIMOKON_INSTALLER_RECEIPT"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			return 64
		}
		// This synthetic child has an independent release file. Killing only
		// its parent must not leave it behind. The bounded wait is also a
		// last-resort cleanup if a failed test loses its parent.
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(os.Getenv("RIMOKON_INSTALLER_RELEASE")); err == nil {
				return 0
			}
			time.Sleep(10 * time.Millisecond)
		}
		return 0
	default:
		return 64
	}
}

func testExecutable(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func commands(t *testing.T, dir string, env []string, input io.Reader) *OSCommands {
	t.Helper()
	p, err := NewOSCommands(dir, env, input)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOSCommandsUsesOnlyExplicitPATH(t *testing.T) {
	root := t.TempDir()
	selected := filepath.Join(root, "tools")
	ambient := filepath.Join(root, "ambient")
	writeFile(t, filepath.Join(selected, "go"), "dummy", 0o755)
	writeFile(t, filepath.Join(selected, "git"), "not executable", 0o644)
	writeFile(t, filepath.Join(ambient, "git"), "dummy", 0o755)
	t.Setenv("PATH", ambient)
	env := []string{"PATH=" + ambient, "PATH=tools"}
	p := commands(t, root, env, nil)
	env[1] = "PATH=" + ambient // the adapter must retain its own environment snapshot
	if got, err := p.LookPath("go"); err != nil || got != filepath.Join(selected, "go") {
		t.Errorf("explicit relative PATH: %q (%v)", got, err)
	}
	if _, err := p.LookPath("git"); err == nil {
		t.Error("looked at the ambient PATH or accepted a nonexecutable file")
	}
	if _, err := commands(t, root, nil, nil).LookPath("git"); err == nil {
		t.Error("missing explicit PATH fell back to environment")
	}
	if got, err := p.LookPath(filepath.Join(ambient, "git")); err != nil || got != filepath.Join(ambient, "git") {
		t.Errorf("explicit absolute executable: %q (%v)", got, err)
	}
}

func TestOSCommandsEnvironmentStreamsAndDirectories(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "build")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	path := filepath.Join(root, "tools")
	t.Setenv("RIMOKON_INSTALLER_AMBIENT", "must not leak")
	p := commands(t, root, []string{helperMode + "=report", "HOME=" + home, "PATH=" + path, "PWD=old", "RIMOKON_INSTALLER_TEST_VALUE=one"}, strings.NewReader("input\n"))
	var out, diagnostic bytes.Buffer
	if err := p.Run(t.Context(), Command{Path: testExecutable(t), Dir: dir, Stdout: &out, Stderr: &diagnostic}); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"cwd": dir, "pwd": dir, "home": home, "path": path, "test": "one", "ambient": "", "input": "input\n"} {
		if got[key] != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
	if diagnostic.String() != "dummy diagnostic" {
		t.Errorf("stderr: %q", diagnostic.String())
	}
}

func TestOSCommandsFailureAndSignals(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		mode   string
		status int
	}{{"exit", 7}, {"signal", 143}} {
		t.Run(tc.mode, func(t *testing.T) {
			p := commands(t, root, []string{helperMode + "=" + tc.mode}, nil)
			err := p.Run(t.Context(), Command{Path: testExecutable(t)})
			if got := commandStatus(err); got != tc.status {
				t.Errorf("status %d from %v, want %d", got, err, tc.status)
			}
		})
	}
	p := commands(t, root, nil, nil)
	if err := p.Run(t.Context(), Command{Path: filepath.Join(root, "missing")}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing executable: %v", err)
	}
	if err := p.Run(t.Context(), Command{Path: "go"}); err == nil {
		t.Error("adapter accepted a nondeterministic executable path")
	}
}

func TestOSCommandsCanceledBeforeLaunch(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "marker")
	p := commands(t, root, []string{helperMode + "=marker", "RIMOKON_INSTALLER_RECEIPT=" + marker}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.Run(ctx, Command{Path: testExecutable(t)}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled launch: %v", err)
	}
	wantAbsent(t, marker)
}

func TestOSCommandsCancelProcessGroup(t *testing.T) {
	root := t.TempDir()
	ready, release := filepath.Join(root, "ready"), filepath.Join(root, "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	p := commands(t, root, []string{helperMode + "=group-parent", "RIMOKON_INSTALLER_RECEIPT=" + ready, "RIMOKON_INSTALLER_RELEASE=" + release}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	var out bytes.Buffer
	go func() { done <- p.Run(ctx, Command{Path: testExecutable(t), Stdout: &out, Stderr: io.Discard}) }()
	var pid int
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(ready); err == nil {
			pid, _ = strconv.Atoi(string(raw))
			if pid > 0 {
				break
			}
		}
		select {
		case err := <-done:
			t.Fatalf("dummy child did not start: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid <= 0 {
		t.Fatal("dummy descendant did not become ready")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || commandStatus(err) != 137 {
			t.Errorf("cancel status: %v (%d)", err, commandStatus(err))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled command did not return")
	}
	// A killed orphan can briefly be a zombie until the namespace reaps it.
	// The synthetic process is considered stopped at that point.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) || processIsZombie(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("cancellation left the dummy descendant running")
}

func processIsZombie(pid int) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	// The second field is a parenthesized name and may contain spaces.
	end := bytes.LastIndexByte(data, ')')
	return end >= 0 && len(data) > end+2 && data[end+2] == 'Z'
}
