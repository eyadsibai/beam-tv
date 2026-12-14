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

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const (
	killAfter = 3 * time.Second // from asking a command to end to making it
	// a command that has ended, or been killed, can leave its output open in something it
	// started: that isn't waited for any longer than this
	outputAfter = killAfter + 2*time.Second
)

// Result is a command that ran: its exit code (-9 for one that a KILL ended, and so on) and what
// it printed.
type Result struct {
	Code     int
	Out, Err string
}

// Run runs argv with input on its stdin (none when it's ""), in a session of its own. Once ctx is
// done the command and all it started are asked to end, then killed, and Run returns ctx's error.
// Any other error is why it couldn't start.
func Run(ctx context.Context, argv, env []string, input string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var out, errs bytes.Buffer
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Env, c.Stdout, c.Stderr = env, &out, &errs
	if input != "" {
		c.Stdin = strings.NewReader(input)
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.WaitDelay = outputAfter
	ended := make(chan struct{})
	defer close(ended)
	c.Cancel = func() error {
		go func() {
			select {
			case <-ended:
			case <-time.After(killAfter):
				syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
			}
		}()
		return syscall.Kill(-c.Process.Pid, syscall.SIGTERM)
	}
	if err := c.Start(); err != nil {
		return Result{}, err
	}
	c.Wait() // how it ended is below; a failed exit isn't Run's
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
