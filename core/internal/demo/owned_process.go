//go:build linux || darwin

package demo

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/proc"
)

// Observe the exit without reaping. The leader PID stays reserved throughout
// all group signalling, including when it has left children behind and exited.
func observeOwned(cmd *exec.Cmd) <-chan error {
	exited := make(chan error, 1)
	go func() { exited <- proc.WaitExit(cmd.Process.Pid, "demo child") }()
	return exited
}

func signalOwned(cmd *exec.Cmd, group bool, signal syscall.Signal) error {
	var err error
	if group {
		err = syscall.Kill(-cmd.Process.Pid, signal)
		// macOS says EPERM when everything in the group has ended and only waits to be reaped, where Linux
		// takes the signal. The group is this program's own, so nothing else can be behind it.
		if errors.Is(err, syscall.ESRCH) || runtime.GOOS == "darwin" && errors.Is(err, syscall.EPERM) {
			err = nil
		}
	}
	if !group || signal == syscall.SIGKILL {
		// Also stop the handle itself in case it changed its process group.
		direct := cmd.Process.Signal(signal)
		if !errors.Is(direct, os.ErrProcessDone) && !errors.Is(direct, syscall.ESRCH) {
			err = errors.Join(err, direct)
		}
	}
	return err
}

// stopOwned gives the control channel a chance to end the child, then signals
// its still-unreaped process group. There is no concurrently running Cmd.Wait.
func stopOwned(cmd *exec.Cmd, group bool, exited <-chan error, grace time.Duration) (observed, signalErr error) {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case observed = <-exited:
		return observed, nil
	case <-timer.C:
	}
	select {
	case observed = <-exited:
		return observed, nil
	default:
	}
	signalErr = signalOwned(cmd, group, syscall.SIGTERM)
	timer.Reset(250 * time.Millisecond)
	select {
	case observed = <-exited:
		return observed, signalErr
	case <-timer.C:
	}
	select {
	case observed = <-exited:
		return observed, signalErr
	default:
	}
	signalErr = errors.Join(signalErr, signalOwned(cmd, group, syscall.SIGKILL))
	return <-exited, signalErr
}

// reapOwned retires any descendants before Wait releases the leader's PID.
// A failed observation may mean ownership is lost; never signal a numeric
// group in that case.
func reapOwned(cmd *exec.Cmd, group bool, observed error) (int, error) {
	var cleanup error
	if observed == nil && group {
		cleanup = signalOwned(cmd, true, syscall.SIGKILL)
	}
	if observed != nil && !errors.Is(observed, syscall.ECHILD) {
		cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if err := errors.Join(observed, cleanup); err != nil {
		return 1, err
	}
	return childExit(waitErr)
}
