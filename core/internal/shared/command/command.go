// Package command runs a program for Beam's servers (beam mcp, beam web): what it prints is
// kept, what's private goes on its stdin, and it ends when it's no longer wanted, with
// whatever it started.
package command

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const (
	killAfter = 3 * time.Second // from asking a command to end to making it
	// a command that has ended, or been killed, can leave its output open in something it
	// started: that isn't waited for any longer than this
	outputAfter = killAfter + 2*time.Second
)

// Stopping is the longest Run takes to return once its ctx is done.
const Stopping = outputAfter

// endGroup kills what's left of the process group pid killAfter after it was asked to end, and
// returns once there's nothing left or it's killed. Its leader may have ended long before: what it
// started keeps the group, and so its id, which no new process can take until the last of them
// has gone.
func endGroup(pid int) {
	for end := time.Now().Add(killAfter); syscall.Kill(-pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			syscall.Kill(-pid, syscall.SIGKILL)
			return
		}
	}
}

// Result is a command that ran: its exit code (-9 for one that a KILL ended, and so on) and what
// it printed.
type Result struct {
	Code     int
	Out, Err string
}

// Run runs argv with input on its stdin (none when it's ""), in a session of its own. Once ctx is
// done the command and all it started are asked to end, then killed, and Run returns ctx's error.
// It returns once none of them is left, within Stopping. Any other error is why it couldn't start.
func Run(ctx context.Context, argv, env []string, input string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var out, errs bytes.Buffer
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Env, c.Stdout, c.Stderr = env, &out, &errs
	// These results go to a web or MCP client. Retain the repair hint without its value.
	c.Env = append(c.Environ(), config.RedactSettingValuesEnv+"=1")
	if input != "" {
		c.Stdin = strings.NewReader(input)
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.WaitDelay = outputAfter
	var gone chan struct{} // closed once nothing of an ended command is left
	c.Cancel = func() error {
		gone = make(chan struct{})
		go func() {
			endGroup(c.Process.Pid)
			close(gone)
		}()
		return syscall.Kill(-c.Process.Pid, syscall.SIGTERM)
	}
	if err := c.Start(); err != nil {
		return Result{}, err
	}
	c.Wait() // how it ended is below; a failed exit isn't Run's
	// Wait returns after Cancel has: then what the command started may still be ending
	if gone != nil {
		<-gone
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	code := c.ProcessState.ExitCode()
	if s, ok := c.ProcessState.Sys().(syscall.WaitStatus); ok && s.Signaled() {
		code = -int(s.Signal())
	}
	return Result{code, py.DecodeReplace(out.Bytes()), py.DecodeReplace(errs.Bytes())}, nil
}

// Why is why a command couldn't start, without its path ("No such file or directory").
func Why(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return py.Strerror(errno)
	}
	if errors.Is(err, exec.ErrNotFound) {
		return py.Strerror(syscall.ENOENT)
	}
	return err.Error()
}
