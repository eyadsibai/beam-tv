package e2e

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Exercise the wrapper's actual kernel supervisor with an owned fake Go
// command whose descendant holds a scratch lock. No Beam or device is run.
func TestNativeE2ERunnerReapsDescendantsOnOuterDeath(t *testing.T) {
	if os.Getenv("BEAM_TEST_OWN_NETWORK") == "0" {
		t.Skip("the packager's build omits namespace integration")
	}
	names := []string{"bash", "sh", "env", "setpriv", "unshare", "true", "flock", "sleep",
		"readlink", "dirname", "mktemp", "chmod", "mkdir", "rm", "ln", "cat", "grep"}
	paths := map[string]string{}
	for _, name := range names {
		path, err := exec.LookPath(name)
		if err != nil {
			supervisorUnavailable(t, name+": "+err.Error())
		}
		paths[name] = path
	}
	probe := exec.Command(paths["setpriv"], "--pdeathsig", "KILL", paths["unshare"],
		"--user", "--map-current-user", "--pid", "--fork", "--kill-child", "--mount-proc", "--", paths["true"])
	if out, err := probe.CombinedOutput(); err != nil {
		supervisorUnavailable(t, err.Error()+": "+string(out))
	}
	wrapper, err := os.ReadFile("../../../tests/e2e/run")
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"build", "test"} {
		for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
			t.Run(phase+"/"+sig.String(), func(t *testing.T) {
				root := t.TempDir()
				tools := filepath.Join(root, "tools")
				for _, dir := range []string{tools, filepath.Join(root, "tests/e2e"), filepath.Join(root, "core")} {
					if err := os.MkdirAll(dir, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				script := filepath.Join(root, "tests/e2e/run")
				if err := os.WriteFile(script, wrapper, 0o700); err != nil {
					t.Fatal(err)
				}
				for _, name := range names {
					if err := os.Symlink(paths[name], filepath.Join(tools, name)); err != nil {
						t.Fatal(err)
					}
				}
				// Bounded even against the old, faulty wrapper: any orphan
				// holds its lock for only six seconds in this private test.
				if err := os.WriteFile(filepath.Join(tools, "go"), []byte(`#!/bin/sh
set -eu
if [ "$1" = "$HOLD_PHASE" ]; then
  flock -x "$LOCK_FILE" sh -c 'printf started > "$READY_FILE"; exec sleep 6' &
  wait
  exit 79
fi
exit 88
`), 0o700); err != nil {
					t.Fatal(err)
				}
				lockPath := filepath.Join(root, "owned.lock")
				readyPath := filepath.Join(root, "started")
				lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { lock.Close() })
				lockFree := func() bool {
					err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
					if err == nil {
						if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
							t.Fatal(err)
						}
						return true
					}
					if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
						t.Fatal(err)
					}
					return false
				}
				output, err := os.Create(filepath.Join(root, "launcher.log"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { output.Close() })
				cmd := exec.Command(paths["bash"], script, "-v")
				cmd.Stdout, cmd.Stderr = output, output
				cmd.Env = []string{
					"PATH=" + tools, "HOME=" + root, "TMPDIR=" + root,
					"HOLD_PHASE=" + phase, "LOCK_FILE=" + lockPath, "READY_FILE=" + readyPath,
					"BEAM_CONTRACT_STRICT=1",
				}
				if phase == "test" {
					artifact := filepath.Join(root, "beam")
					if err := os.WriteFile(artifact, []byte("release artifact"), 0o700); err != nil {
						t.Fatal(err)
					}
					cmd.Env = append(cmd.Env, "BEAM_E2E_BEAM="+artifact)
				}
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- cmd.Wait() }()
				waited := false
				t.Cleanup(func() {
					if !waited {
						_ = cmd.Process.Kill()
						select {
						case <-done:
						case <-time.After(8 * time.Second):
							t.Error("owned fake wrapper did not stop")
						}
					}
					// On red, let the bounded private orphan expire so no
					// process survives the fixture.
					if !pollLauncher(8*time.Second, lockFree) {
						t.Error("bounded owned lock was never released")
					}
				})
				if !pollLauncher(8*time.Second, func() bool {
					_, err := os.Stat(readyPath)
					return err == nil && !lockFree()
				}) {
					t.Fatal("fake descendant never acquired its scratch lock")
				}
				if err := cmd.Process.Signal(sig); err != nil {
					t.Fatal(err)
				}
				select {
				case err = <-done:
					waited = true
					var exit *exec.ExitError
					if !errors.As(err, &exit) {
						t.Fatalf("wrapper death did not produce an exit status: %v", err)
					}
					if sig == syscall.SIGTERM && exit.ExitCode() != 143 {
						t.Errorf("TERM exit = %d, want 143", exit.ExitCode())
					}
				case <-time.After(2 * time.Second):
					t.Error("wrapper did not exit promptly after outer signal")
				}
				if !pollLauncher(2*time.Second, lockFree) {
					t.Error("owned fake descendant still holds its lock after outer wrapper death")
				}
				if sig == syscall.SIGTERM && waited {
					entries, err := os.ReadDir(root)
					if err != nil {
						t.Fatal(err)
					}
					for _, entry := range entries {
						if strings.HasPrefix(entry.Name(), "tmp.") {
							t.Error("TERM left the wrapper's staged scratch directory")
						}
					}
				}
			})
		}
	}
}

func supervisorUnavailable(t *testing.T, reason string) {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") == "true" || os.Getenv("BEAM_CONTRACT_STRICT") != "" ||
		os.Getenv("BEAM_TEST_OWN_NETWORK") == "1" {
		t.Fatalf("native E2E kernel supervisor unavailable: %s", reason)
	}
	t.Skip("native E2E kernel supervisor unavailable: " + reason)
}

func pollLauncher(limit time.Duration, ready func() bool) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if ready() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return ready()
}
