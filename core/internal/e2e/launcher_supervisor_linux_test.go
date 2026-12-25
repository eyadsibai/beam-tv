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

var launcherSupervisorTools = []string{"bash", "sh", "env", "setpriv", "unshare", "true", "flock", "sleep",
	"readlink", "dirname", "mktemp", "chmod", "mkdir", "rm", "ln", "cat", "grep"}

// Exercise the actual outer-death test's preflight through a self-test
// invocation. An owned fake setpriv records its arguments and refuses the
// namespace before the runner or any simulator can start.
func TestNativeE2ESupervisorPreflightPolicy(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	const denied = "unshare: unshare failed: Operation not permitted"
	for _, tc := range []struct {
		name, hosted, strict, own, missing, diagnostic, probeExit string
		wantFail, wantProbe                                       bool
	}{
		{"hosted package kernel refusal", "true", "", "", "", denied, "1", false, true},
		{"hosted package permission denial", "true", "", "", "", "unshare: mount /proc failed: Permission denied", "1", false, true},
		{"hosted proc mount refusal", "true", "", "", "", "unshare: mount proc on /proc failed: Operation not permitted", "1", false, true},
		{"hosted unsupported kernel", "true", "", "", "", "unshare: unshare failed: Function not implemented", "1", false, true},
		{"hosted unavailable namespace kind", "true", "", "", "", "unshare: unshare failed: Invalid argument", "1", false, true},
		{"nonstrict local kernel refusal", "", "", "", "", denied, "1", false, true},
		{"strict kernel refusal", "", "1", "", "", denied, "1", true, true},
		{"hosted strict kernel refusal", "true", "1", "", "", denied, "1", true, true},
		{"explicit required kernel refusal", "", "", "1", "", denied, "1", true, true},
		{"explicit packager opt-out", "true", "1", "0", "", denied, "1", false, false},
		{"hosted missing tool", "true", "", "", "unshare", denied, "1", true, false},
		{"local missing tool", "", "", "", "unshare", denied, "1", false, false},
		{"strict missing tool", "", "1", "", "unshare", denied, "1", true, false},
		{"hosted unexpected command error", "true", "", "", "", "unshare: unrecognized option", "1", true, true},
		{"local unexpected command error", "", "", "", "", "unshare: unrecognized option", "1", true, true},
		{"hosted setpriv error", "true", "", "", "", "setpriv: failed: Operation not permitted", "1", true, true},
		{"hosted execution denied", "true", "", "", "", "unshare: failed to execute /fixture/true: Permission denied", "1", true, true},
		{"hosted unrelated mount denied", "true", "", "", "", "unshare: mount /fixture failed: Permission denied", "1", true, true},
		{"hosted unexpected probe exit", "true", "", "", "", denied, "2", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tools := filepath.Join(root, "bin")
			if err := os.Mkdir(tools, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, name := range launcherSupervisorTools {
				if name == tc.missing {
					continue
				}
				body := "exit 97\n"
				if name == "setpriv" {
					body = `printf '%s\n%s\n' "$LC_ALL" "$*" > "$PROBE_WITNESS"
printf '%s\n' "$PROBE_DIAGNOSTIC" >&2
exit "$PROBE_EXIT"
`
				}
				if err := os.WriteFile(filepath.Join(tools, name), []byte("#!"+sh+"\n"+body), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			witness := filepath.Join(root, "probe")
			cmd := exec.Command(self, "-test.run=^TestNativeE2ERunnerReapsDescendantsOnOuterDeath$", "-test.v")
			cmd.Env = []string{
				"HOME=" + root, "TMPDIR=" + root, "PATH=" + tools, "BEAM_NO_DISCOVERY=1", "GORACE=atexit_sleep_ms=0",
				"GITHUB_ACTIONS=" + tc.hosted, "RIMOKON_CONTRACT_STRICT=" + tc.strict, "RIMOKON_TEST_OWN_NETWORK=" + tc.own,
				"LC_ALL=POSIX", "PROBE_WITNESS=" + witness, "PROBE_DIAGNOSTIC=" + tc.diagnostic, "PROBE_EXIT=" + tc.probeExit,
			}
			out, err := cmd.CombinedOutput()
			wantStatus := "--- SKIP: TestNativeE2ERunnerReapsDescendantsOnOuterDeath"
			if tc.wantFail {
				wantStatus = "--- FAIL: TestNativeE2ERunnerReapsDescendantsOnOuterDeath"
			}
			if (err != nil) != tc.wantFail || !strings.Contains(string(out), wantStatus) {
				t.Errorf("preflight result = %v, want %s: %s", err, wantStatus, out)
			}
			if tc.wantProbe {
				if !strings.Contains(string(out), tc.diagnostic) {
					t.Errorf("preflight lost its diagnostic: %s", out)
				}
				data, err := os.ReadFile(witness)
				if err != nil || !strings.HasPrefix(string(data), "C\n") || !strings.Contains(string(data), "--pid --fork --kill-child --mount-proc --") {
					t.Errorf("namespace preflight was not invoked: %q %v", data, err)
				}
			} else if _, err := os.Stat(witness); !os.IsNotExist(err) {
				t.Errorf("unexpected namespace preflight: %v", err)
			}
		})
	}
}

// Exercise the wrapper's actual kernel supervisor with an owned fake Go
// command whose descendant holds a scratch lock. No Beam or device is run.
func TestNativeE2ERunnerReapsDescendantsOnOuterDeath(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_OWN_NETWORK") == "0" {
		t.Skip("the packager's build omits namespace integration")
	}
	paths := map[string]string{}
	for _, name := range launcherSupervisorTools {
		path, err := exec.LookPath(name)
		if err != nil {
			supervisorToolUnavailable(t, name+": "+err.Error())
		}
		paths[name] = path
	}
	probe := exec.Command(paths["setpriv"], "--pdeathsig", "KILL", paths["unshare"],
		"--user", "--map-current-user", "--pid", "--fork", "--kill-child", "--mount-proc", "--", paths["true"])
	// util-linux reports the kernel's refusal as a diagnostic. Make
	// its language deterministic before classifying a restricted build.
	probe.Env = append(os.Environ(), "LC_ALL=C")
	if out, err := probe.CombinedOutput(); err != nil {
		reason := err.Error() + ": " + string(out)
		if !supervisorRequired() && namespaceProbeUnavailable(err, out) {
			t.Skip("native E2E kernel supervisor unavailable: " + reason)
		}
		t.Fatalf("native E2E kernel supervisor unavailable: %s", reason)
	}
	wrapper, err := os.ReadFile("../../../tests/e2e/run")
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"build", "test", "three parts"} {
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
				for _, name := range launcherSupervisorTools {
					if err := os.Symlink(paths[name], filepath.Join(tools, name)); err != nil {
						t.Fatal(err)
					}
				}
				// Bounded even against the old, faulty wrapper: any orphan
				// holds its lock for only six seconds in this private test.
				if err := os.WriteFile(filepath.Join(tools, "go"), []byte(`#!/bin/sh
set -eu
phase=$1
if [ "$HOLD_PHASE" = "three parts" ]; then
  case "$*" in *./internal/e2e/real) phase=$HOLD_PHASE ;; esac
fi
if [ "$phase" = "$HOLD_PHASE" ]; then
  flock -s "$LOCK_FILE" sh -c 'printf started >> "$READY_FILE"; exec sleep 6' &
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
					"RIMOKON_CONTRACT_STRICT=1",
				}
				started := "started"
				if phase == "three parts" {
					started += "startedstarted"
				}
				if phase != "build" {
					artifact := filepath.Join(root, "beam")
					if err := os.WriteFile(artifact, []byte("release artifact"), 0o700); err != nil {
						t.Fatal(err)
					}
					cmd.Env = append(cmd.Env, "RIMOKON_E2E_BEAM="+artifact)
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
					got, err := os.ReadFile(readyPath)
					return err == nil && string(got) == started && !lockFree()
				}) {
					t.Fatal("fake descendants never acquired their scratch lock")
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

// Strict and explicitly namespace-required runs exercise the actual
// supervisor. A package check may also run in GitHub Actions without
// having permission to create user or PID namespaces.
func supervisorRequired() bool {
	return os.Getenv("RIMOKON_CONTRACT_STRICT") != "" || os.Getenv("RIMOKON_TEST_OWN_NETWORK") == "1"
}

func supervisorToolUnavailable(t *testing.T, reason string) {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") == "true" || supervisorRequired() {
		t.Fatalf("native E2E kernel supervisor unavailable: %s", reason)
	}
	t.Skip("native E2E kernel supervisor unavailable: " + reason)
}

// Classify only util-linux's actual kernel denials/unsupported namespace
// errors. Missing tools, launch errors and unexpected command failures
// must remain visible to the package check.
func namespaceProbeUnavailable(err error, output []byte) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return false
	}
	message, ok := strings.CutPrefix(strings.TrimSpace(string(output)), "unshare: ")
	if !ok || strings.Contains(message, "\n") {
		return false
	}
	operation, failure, ok := strings.Cut(message, ": ")
	if !ok {
		return false
	}
	denied := failure == "Operation not permitted" || failure == "Permission denied"
	switch operation {
	case "unshare failed":
		return denied || failure == "Function not implemented" || failure == "Invalid argument"
	case "mount /proc failed", "mount proc on /proc failed":
		return denied
	default:
		return false
	}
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
