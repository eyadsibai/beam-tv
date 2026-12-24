package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const lifetimeRole = "RIMOKON_INSTALLER_LIFETIME_FIXTURE"
const lifetimeDir = "RIMOKON_INSTALLER_LIFETIME_DIR"
const lifetimeParent = "RIMOKON_INSTALLER_LIFETIME_PARENT"
const lifetimeExit = "RIMOKON_INSTALLER_LIFETIME_EXIT"

// A compiler can exit while its worker keeps the copied output pipe open.
// A separate owned test group retains the same pipe too, to prove the group
// cleanup never signals an unrelated group. No installer shell/tool runs.
func TestOSCommandsStopsOutputHoldingWorkerAfterLeaderExit(t *testing.T) {
	if role := os.Getenv(lifetimeRole); role != "" {
		lifetimeFixture(t, role, os.Getenv(lifetimeDir))
		return
	}
	for _, tc := range []struct {
		name            string
		cancelAfterExit bool
		status          int
	}{
		{"normal leader exit", false, 0},
		{"cancel after exit", true, 0},
		{"nonzero leader exit", false, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			p := commands(t, root, []string{lifetimeRole + "=leader", lifetimeDir + "=" + root, lifetimeExit + "=" + strconv.Itoa(tc.status),
				"HOME=" + root, "BEAM_NO_DISCOVERY=1", "GORACE=atexit_sleep_ms=0"}, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			deadline, stop := context.WithTimeout(t.Context(), 8*time.Second)
			defer stop()
			var output bytes.Buffer
			executable := testExecutable(t)
			done := make(chan error, 1)
			go func() {
				done <- p.Run(ctx, Command{Path: executable, Args: []string{"-test.run=^TestOSCommandsStopsOutputHoldingWorkerAfterLeaderExit$"}, Stdout: &output, Stderr: &output})
			}()
			waited := false
			var owned, escaped func() bool
			defer func() {
				_ = os.WriteFile(filepath.Join(root, "release"), nil, 0o600)
				if !waited {
					cancel()
					select {
					case <-done:
					case <-deadline.Done():
						t.Error("dummy command did not end")
					}
				}
				cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
				defer stop()
				for _, unlocked := range []func() bool{owned, escaped} {
					if unlocked != nil {
						lifetimeWait(t, cleanup, unlocked, "fixture worker survived cleanup")
					}
				}
			}()
			// Both workers hold locks before the leader exits. The owned
			// worker writes orphaned only once its actual parent disappears.
			lifetimeWait(t, deadline, func() bool { _, err := os.Stat(filepath.Join(root, "owned-orphaned")); return err == nil }, "leader exit")
			if runtime.GOOS == "linux" {
				raw, err := os.ReadFile(filepath.Join(root, "owned-orphaned"))
				if err != nil {
					t.Fatal(err)
				}
				leader, err := strconv.Atoi(string(raw))
				if err != nil {
					t.Fatal(err)
				}
				if pgid, err := syscall.Getpgid(leader); err != nil || pgid != leader {
					t.Errorf("leader PID/group was reaped during output drain: %d, %v", pgid, err)
				}
			}
			owned = lifetimeLock(t, filepath.Join(root, "owned-lock"))
			escaped = lifetimeLock(t, filepath.Join(root, "escaped-lock"))
			if owned() || escaped() {
				t.Fatal("fixture workers did not hold their locks")
			}
			if tc.cancelAfterExit {
				cancel()
			}
			select {
			case err := <-done:
				waited = true
				if tc.status != 0 {
					if commandStatus(err) != tc.status || errors.Is(err, exec.ErrWaitDelay) {
						t.Errorf("nonzero leader status changed: %v (%d)", err, commandStatus(err))
					}
				} else if !errors.Is(err, exec.ErrWaitDelay) {
					t.Errorf("held output status: %v, want ErrWaitDelay", err)
				}
				if tc.cancelAfterExit && !errors.Is(err, context.Canceled) {
					t.Errorf("held output cancellation was lost: %v", err)
				}
			case <-deadline.Done():
				t.Fatal("held output did not return within the bound")
			}
			check, endCheck := context.WithTimeout(t.Context(), 2*time.Second)
			defer endCheck()
			lifetimeWait(t, check, owned, "command returned while its owned worker still held the lock")
			if escaped() {
				t.Error("cleanup signalled the separate fixture group")
			}
			if err := os.WriteFile(filepath.Join(root, "release"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			lifetimeWait(t, deadline, escaped, "escaped fixture release")
		})
	}
}

func lifetimeFixture(t *testing.T, role, root string) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	switch role {
	case "leader":
		for _, worker := range []string{"owned", "escaped"} {
			child := exec.Command(testExecutable(t), "-test.run=^TestOSCommandsStopsOutputHoldingWorkerAfterLeaderExit$")
			child.Env = append(os.Environ(), lifetimeRole+"="+worker, lifetimeParent+"="+strconv.Itoa(os.Getpid()))
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
			if worker == "escaped" {
				child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			}
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			lifetimeWait(t, ctx, func() bool { _, err := os.Stat(filepath.Join(root, worker+"-ready")); return err == nil }, "worker readiness")
		}
		status, err := strconv.Atoi(os.Getenv(lifetimeExit))
		if err != nil {
			t.Fatal(err)
		}
		os.Exit(status)
	case "owned", "escaped":
		leader, err := strconv.Atoi(os.Getenv(lifetimeParent))
		if err != nil || leader != os.Getppid() {
			t.Fatalf("unexpected fixture parent: %d, %v", leader, err)
		}
		f, err := os.OpenFile(filepath.Join(root, role+"-lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, role+"-ready"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		lifetimeWait(t, ctx, func() bool { return os.Getppid() != leader }, "worker reparenting")
		marker := filepath.Join(root, role+"-orphaned")
		if err := os.WriteFile(marker+".part", []byte(strconv.Itoa(leader)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(marker+".part", marker); err != nil {
			t.Fatal(err)
		}
		lifetimeWait(t, ctx, func() bool { _, err := os.Stat(filepath.Join(root, "release")); return err == nil }, "worker release")
	default:
		t.Fatalf("unexpected test role %q", role)
	}
}

func lifetimeLock(t *testing.T, path string) func() bool {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return func() bool {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
			t.Fatal(err)
		}
		return true
	}
}

func lifetimeWait(t *testing.T, ctx context.Context, ready func() bool, reason string) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatal(reason)
		case <-ticker.C:
		}
	}
}

func TestOSCommandsPreservesCombinedAndDirectOutput(t *testing.T) {
	if role := os.Getenv(lifetimeRole); role == "short" {
		fmt.Fprint(os.Stdout, "first stdout\n")
		fmt.Fprint(os.Stderr, "stderr\n")
		fmt.Fprint(os.Stdout, "last stdout\n")
		os.Exit(7)
	}
	root := t.TempDir()
	p := commands(t, root, []string{lifetimeRole + "=short", "HOME=" + root, "BEAM_NO_DISCOVERY=1", "GORACE=atexit_sleep_ms=0"}, nil)
	const expected = "first stdout\nstderr\nlast stdout\n"
	t.Run("no copied streams", func(t *testing.T) {
		marker := filepath.Join(root, "marker")
		p := commands(t, root, []string{helperMode + "=marker", "RIMOKON_INSTALLER_RECEIPT=" + marker, "BEAM_NO_DISCOVERY=1"}, nil)
		if err := p.Run(t.Context(), Command{Path: testExecutable(t)}); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(marker); err != nil || string(data) != "ran" {
			t.Errorf("ordinary command marker %q: %v", data, err)
		}
	})
	t.Run("one copied writer", func(t *testing.T) {
		var out bytes.Buffer
		err := p.Run(t.Context(), Command{Path: testExecutable(t), Args: []string{"-test.run=^TestOSCommandsPreservesCombinedAndDirectOutput$"}, Stdout: &out, Stderr: &out})
		if commandStatus(err) != 7 || out.String() != expected || errors.Is(err, exec.ErrWaitDelay) {
			t.Errorf("combined output %q, exit %d: %v", out.String(), commandStatus(err), err)
		}
	})
	t.Run("direct file", func(t *testing.T) {
		file, err := os.Create(filepath.Join(root, "output"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		err = p.Run(t.Context(), Command{Path: testExecutable(t), Args: []string{"-test.run=^TestOSCommandsPreservesCombinedAndDirectOutput$"}, Stdout: file, Stderr: file})
		if commandStatus(err) != 7 || errors.Is(err, exec.ErrWaitDelay) {
			t.Errorf("direct exit %d: %v", commandStatus(err), err)
		}
		data, err := os.ReadFile(file.Name())
		if err != nil || string(data) != expected {
			t.Errorf("direct output %q: %v", data, err)
		}
	})
}

func TestOSCommandsStartFailureClosesPreparedPipes(t *testing.T) {
	// Linux exposes the descriptors directly. Check the actual adapter's
	// Start-error path, where none of the stream copy goroutines begin.
	countPipes := func() int {
		t.Helper()
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Skip("process descriptor inventory unavailable")
		}
		count := 0
		for _, entry := range entries {
			target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name()))
			if err == nil && strings.HasPrefix(target, "pipe:[") {
				count++
			}
		}
		return count
	}
	root := t.TempDir()
	p := commands(t, root, []string{"HOME=" + root, "BEAM_NO_DISCOVERY=1"}, strings.NewReader("input"))
	var out, diagnostic bytes.Buffer
	missing := Command{Path: filepath.Join(root, "missing"), Stdout: &out, Stderr: &diagnostic}
	// Finalizers must not mask a missing explicit cleanup.
	previous := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(previous)
	before := countPipes()
	for range 32 {
		if err := p.Run(t.Context(), missing); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing executable: %v", err)
		}
	}
	if after := countPipes(); after > before {
		t.Fatalf("start failures leaked prepared pipe descriptors: before %d, after %d", before, after)
	}
}
