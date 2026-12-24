package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

const peekReapRole = "RIMOKON_TEST_PEEK_REAP_ROLE"
const peekReapDir = "RIMOKON_TEST_PEEK_REAP_DIR"

// A viewer that exits while an escaped descendant holds copied output must
// still reserve its group ID until the group's final signal. The observer
// cannot be Cmd.Wait, which reaps the leader before it waits for the pipe.
func TestPeekViewerExitKeepsPIDReserved(t *testing.T) {
	if role := os.Getenv(peekReapRole); role != "" {
		peekReapFixture(t, role, os.Getenv(peekReapDir))
		return
	}
	dir := sandbox(t, "")
	var output bytes.Buffer // forces exec.Cmd to copy output through a pipe
	viewer := exec.Command(os.Args[0], "-test.run=^TestPeekViewerExitKeepsPIDReserved$")
	viewer.Env = append(os.Environ(), peekReapRole+"=leader", peekReapDir+"="+dir, "GORACE=atexit_sleep_ms=0")
	viewer.Stdout, viewer.Stderr = &output, &output
	viewer.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	viewer.WaitDelay = 300 * time.Millisecond
	if err := viewer.Start(); err != nil {
		t.Fatal(err)
	}
	observation := watchPeekViewer(viewer, func() {})
	stopped := false
	defer func() {
		if !stopped {
			stopPeekViewer(viewer, observation)
		}
		// Both fake descendants also have their own deadline. Let the one
		// outside the owned viewer group finish regardless of test outcome.
		os.WriteFile(filepath.Join(dir, "release"), nil, 0o600)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	peekMarker(t, ctx, filepath.Join(dir, "owned-ready"))
	peekMarker(t, ctx, filepath.Join(dir, "escaped-ready"))
	owned := peekReapLock(t, filepath.Join(dir, "owned-lock"))
	escaped := peekReapLock(t, filepath.Join(dir, "escaped-lock"))
	if owned() || escaped() {
		t.Fatal("viewer fixture descendants did not keep their locks")
	}
	if err := os.WriteFile(filepath.Join(dir, "close"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-observation.done:
	case <-ctx.Done():
		t.Fatal("viewer exit observation blocked on an escaped child's output")
	}
	if observation.err != nil {
		t.Fatal(observation.err)
	}
	if viewer.ProcessState != nil {
		t.Error("viewer was reaped before its owned group could be stopped")
	}
	if runtime.GOOS == "linux" {
		if pgid, err := syscall.Getpgid(viewer.Process.Pid); err != nil || pgid != viewer.Process.Pid {
			t.Errorf("viewer PID/group is no longer reserved: pgid %d, %v", pgid, err)
		}
	}
	if owned() || escaped() {
		t.Fatal("unexpected descendant exit before group shutdown")
	}
	if err := stopPeekViewer(viewer, observation); err != nil {
		t.Fatal(err)
	}
	stopped = true
	if viewer.ProcessState == nil || !viewer.ProcessState.Success() {
		t.Errorf("viewer was not reaped with its ordinary exit: %v", viewer.ProcessState)
	}
	peekReapUntil(t, ctx, owned, "owned group descendant did not stop")
	if escaped() {
		t.Error("shutdown signalled the escaped, separate group")
	}
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	peekReapUntil(t, ctx, escaped, "escaped fixture descendant did not stop")
}

func peekReapLock(t *testing.T, path string) func() bool {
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

func peekReapUntil(t *testing.T, ctx context.Context, ready func() bool, message string) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatal(message)
		case <-ticker.C:
		}
	}
}

func peekReapFixture(t *testing.T, role, dir string) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	switch role {
	case "leader":
		for _, kind := range []string{"owned", "escaped"} {
			child := exec.Command(os.Args[0], "-test.run=^TestPeekViewerExitKeepsPIDReserved$")
			child.Env = append(os.Environ(), peekReapRole+"="+kind)
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
			if kind == "escaped" {
				child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			}
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			// Deliberately leave both descendants running past the leader's
			// ordinary exit, holding the pipe inherited from the viewer.
			peekMarker(t, ctx, filepath.Join(dir, kind+"-ready"))
		}
		peekMarker(t, ctx, filepath.Join(dir, "close"))
	case "owned", "escaped":
		f, err := os.OpenFile(filepath.Join(dir, role+"-lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, role+"-ready"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		peekMarker(t, ctx, filepath.Join(dir, "release"))
	default:
		t.Fatalf("unexpected viewer reap fixture role %q", role)
	}
}

// Wait4 with WUNTRACED and without WCONTINUED reports a stop as 0x7f
// with its signal in the next byte. Go's BSD WaitStatus.Stopped rejects
// the SIGSTOP encoding because Darwin also uses it for continuation.
// The fixture has not continued the child and did not request those
// events, so require the exact SIGSTOP status on both platforms.
func peekViewerStopStatus(status syscall.WaitStatus, signal syscall.Signal) bool {
	return status == (syscall.WaitStatus(signal)<<8 | 0x7f)
}

func TestPeekViewerStopStatus(t *testing.T) {
	// Wait4 requests WUNTRACED only, never WCONTINUED. The Darwin
	// continuation encoding aliases the stop status, so this test only
	// classifies statuses within that wait protocol.
	for _, tc := range []struct {
		name   string
		status syscall.WaitStatus
		signal syscall.Signal
		want   bool
	}{
		{"Darwin observed SIGSTOP", 0x117f, 17, true},
		{"Linux SIGSTOP", 0x137f, 19, true},
		{"Darwin different stop signal", 0x127f, 17, false},
		{"Linux different stop signal", 0x147f, 19, false},
		{"Linux continued", 0xffff, 19, false},
		{"normal exit", 0, 19, false},
		{"nonzero exit", 0x0500, 19, false},
		{"terminated by signal", 15, 19, false},
		{"core dump", 0x8b, 19, false},
		{"different extended status", 0x0100137f, 19, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := peekViewerStopStatus(tc.status, tc.signal); got != tc.want {
				t.Errorf("raw status %#x with SIGSTOP %d: got %t, want %t", tc.status, tc.signal, got, tc.want)
			}
		})
	}
}

// Observe both an immediate exit and a stopped child. On Darwin waitid can
// report a stop as an exit, so the observer uses NOTE_EXIT instead.
func TestPeekViewerObserverOnlyReportsExit(t *testing.T) {
	sandbox(t, "")
	for _, tc := range []struct {
		name, script string
		stopped      bool
	}{
		{"immediate", "exit 0", false},
		{"stopped then exited", "kill -STOP $$; exit 0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viewer := exec.Command("/bin/sh", "-c", tc.script)
			viewer.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := viewer.Start(); err != nil {
				t.Fatal(err)
			}
			observation := watchPeekViewer(viewer, func() {})
			clean := false
			defer func() {
				if !clean {
					viewer.Process.Kill()
					stopPeekViewer(viewer, observation)
				}
			}()
			if tc.stopped {
				// Wait for the actual stop event without consuming an exit.
				var status syscall.WaitStatus
				var err error
				var pid int
				for {
					pid, err = syscall.Wait4(viewer.Process.Pid, &status, syscall.WUNTRACED, nil)
					if err != syscall.EINTR {
						break
					}
				}
				if err != nil || pid != viewer.Process.Pid || !peekViewerStopStatus(status, syscall.SIGSTOP) {
					// An unexpected exit event could already have reaped the
					// subprocess here. Never signal that number afterward.
					if pid == viewer.Process.Pid && (status.Exited() || status.Signaled()) {
						clean = true
						viewer.Wait()
					}
					t.Fatalf("viewer did not stop: %d %v %v", pid, status, err)
				}
				select {
				case <-observation.done:
					t.Fatal("viewer observer mistook a stop for exit")
				case <-time.After(100 * time.Millisecond):
					// A stopped child cannot exit until it is continued.
				}
				if err := viewer.Process.Signal(syscall.SIGCONT); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-observation.done:
			case <-time.After(3 * time.Second):
				t.Fatal("viewer exit wasn't observed")
			}
			if observation.err != nil || viewer.ProcessState != nil {
				t.Fatalf("viewer observed but reaped or failed: %v, %v", observation.err, viewer.ProcessState)
			}
			err := stopPeekViewer(viewer, observation)
			clean = true
			if err != nil || viewer.ProcessState == nil || !viewer.ProcessState.Success() {
				t.Fatalf("viewer ordinary exit lost: %v, %v", err, viewer.ProcessState)
			}
		})
	}
}
