package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

const movedRole = "RIMOKON_INSTALLER_MOVED_GROUP_FIXTURE"
const movedRoot = "RIMOKON_INSTALLER_MOVED_GROUP_ROOT"
const movedTarget = "RIMOKON_INSTALLER_MOVED_GROUP_TARGET"
const movedWorker = "RIMOKON_INSTALLER_MOVED_GROUP_WORKER"

// A command can leave the process group assigned at Start. Cancel still
// owns the command itself, even if its original group is now empty or has
// workers. The supervisor has its own test process group, and must survive.
func TestOSCommandsCancelsLeaderThatLeavesItsGroup(t *testing.T) {
	root := os.Getenv(movedRoot)
	role := os.Getenv(movedRole)
	if role != "" && !filepath.IsAbs(root) {
		t.Fatal("fixture requires an absolute scratch root")
	}
	worker := os.Getenv(movedWorker) == "true"
	switch role {
	case "supervisor":
		checkMovedGroupCancellation(t, root, worker)
		return
	case "leader":
		movedGroupLeader(t, root, worker)
		return
	case "worker":
		holdMovedGroupLock(t, root, "worker")
		return
	case "":
	default:
		t.Fatalf("unknown moved group fixture role %q", role)
	}
	for _, worker := range []bool{false, true} {
		t.Run(fmt.Sprintf("original worker=%t", worker), func(t *testing.T) {
			root := t.TempDir()
			// Put the supervisor in its own group, so the fixture never moves
			// into the go test runner's or the user's terminal group.
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, testExecutable(t), "-test.run=^TestOSCommandsCancelsLeaderThatLeavesItsGroup$")
			cmd.Env = []string{movedRole + "=supervisor", movedRoot + "=" + root, movedWorker + "=" + strconv.FormatBool(worker),
				"HOME=" + root, "BEAM_NO_DISCOVERY=1", "GORACE=atexit_sleep_ms=0"}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			defer os.WriteFile(filepath.Join(root, "release"), nil, 0o600)
			if err := cmd.Run(); err != nil {
				t.Fatalf("owned supervisor failed: %v\n%s", err, output.String())
			}
		})
	}
}

func checkMovedGroupCancellation(t *testing.T, root string, worker bool) {
	pgid, err := syscall.Getpgid(0)
	if err != nil || pgid != os.Getpid() {
		t.Fatalf("supervisor does not own its group: %d, %v", pgid, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	deadline, expire := context.WithTimeout(t.Context(), 10*time.Second)
	defer expire()
	p := commands(t, root, []string{movedRole + "=leader", movedRoot + "=" + root,
		movedTarget + "=" + strconv.Itoa(pgid), movedWorker + "=" + strconv.FormatBool(worker),
		"HOME=" + root, "BEAM_NO_DISCOVERY=1", "GORACE=atexit_sleep_ms=0"}, nil)
	var output bytes.Buffer
	done := make(chan error, 1)
	executable := testExecutable(t)
	go func() {
		done <- p.Run(ctx, Command{Path: executable, Args: []string{"-test.run=^TestOSCommandsCancelsLeaderThatLeavesItsGroup$"}, Stdout: &output, Stderr: &output})
	}()
	waited := false
	var leaderLock, workerLock func() bool
	defer func() {
		_ = os.WriteFile(filepath.Join(root, "release"), nil, 0o600)
		if !waited {
			cancel()
			select {
			case <-done:
			case <-deadline.Done():
				t.Error("fixture command did not stop after release")
			}
		}
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		for _, unlocked := range []func() bool{leaderLock, workerLock} {
			if unlocked != nil {
				lifetimeWait(t, cleanup, unlocked, "moved group fixture survived cleanup")
			}
		}
	}()
	lifetimeWait(t, deadline, func() bool { _, err := os.Stat(filepath.Join(root, "leader-ready")); return err == nil }, "moved leader readiness")
	data, err := os.ReadFile(filepath.Join(root, "leader-ready"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		t.Fatal(err)
	}
	if actual, err := syscall.Getpgid(pid); err != nil || actual != pgid {
		t.Fatalf("leader did not move into the supervisor group: %d, %v", actual, err)
	}
	leaderLock = lifetimeLock(t, filepath.Join(root, "leader-lock"))
	if leaderLock() {
		t.Fatal("leader did not retain its lock after moving")
	}
	if worker {
		workerLock = lifetimeLock(t, filepath.Join(root, "worker-lock"))
		if workerLock() {
			t.Fatal("original group worker did not retain its lock")
		}
	}
	cancel()
	select {
	case err := <-done:
		waited = true
		if !errors.Is(err, context.Canceled) || commandStatus(err) != 137 {
			t.Errorf("moved leader cancel status: %v (%d)", err, commandStatus(err))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not stop the leader that left its original group")
	}
	lifetimeWait(t, deadline, leaderLock, "moved leader was left alive")
	if worker {
		lifetimeWait(t, deadline, workerLock, "original group worker was left alive")
	}
}

func movedGroupLeader(t *testing.T, root string, worker bool) {
	if pgid, err := syscall.Getpgid(0); err != nil || pgid != os.Getpid() {
		t.Fatalf("command was not given its own group: %d, %v", pgid, err)
	}
	if worker {
		child := exec.Command(testExecutable(t), "-test.run=^TestOSCommandsCancelsLeaderThatLeavesItsGroup$")
		child.Env = append(os.Environ(), movedRole+"=worker")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		defer child.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		lifetimeWait(t, ctx, func() bool { _, err := os.Stat(filepath.Join(root, "worker-ready")); return err == nil }, "original group worker readiness")
	}
	target, err := strconv.Atoi(os.Getenv(movedTarget))
	if err != nil || target != os.Getppid() {
		t.Fatalf("invalid owned supervisor group: %d, %v", target, err)
	}
	if err := syscall.Setpgid(0, target); err != nil {
		t.Fatal(err)
	}
	holdMovedGroupLock(t, root, "leader")
}

func holdMovedGroupLock(t *testing.T, root, role string) {
	f, err := os.OpenFile(filepath.Join(root, role+"-lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, role+"-ready")
	if err := os.WriteFile(marker+".part", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(marker+".part", marker); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	lifetimeWait(t, ctx, func() bool { _, err := os.Stat(filepath.Join(root, "release")); return err == nil }, "fixture release")
}
