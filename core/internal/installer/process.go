package installer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// OSCommands runs the installer's explicit commands in a snapshot of the
// supplied environment. Relative PATH entries are resolved against the caller's
// explicitly supplied working directory, never against the adapter's own.
type OSCommands struct {
	directory   string
	environment []string
	stdin       io.Reader
}

func NewOSCommands(directory string, environment []string, stdin io.Reader) (*OSCommands, error) {
	if !filepath.IsAbs(directory) {
		return nil, errors.New("an absolute invocation directory is required")
	}
	return &OSCommands{directory: filepath.Clean(directory), environment: append([]string{}, environment...), stdin: stdin}, nil
}

// envValue matches the last-value-wins behavior of exec.Cmd.Env, including an
// explicitly empty value. It never falls back to the process's environment.
func envValue(environment []string, key string) string {
	prefix := key + "="
	for i := len(environment) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(environment[i], prefix); ok {
			return value
		}
	}
	return ""
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && syscall.Access(path, 1) == nil
}

func (p *OSCommands) LookPath(name string) (string, error) {
	if filepath.IsAbs(name) {
		if executable(name) {
			return name, nil
		}
	} else if name != "" && filepath.Base(name) == name {
		for _, dir := range filepath.SplitList(envValue(p.environment, "PATH")) {
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(p.directory, dir)
			}
			path := filepath.Join(dir, name)
			if executable(path) {
				return path, nil
			}
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// commandExitedBySignal gives the caller the shell's 128+signal status while
// retaining the underlying exec/context error for errors.Is and errors.As.
type commandExitedBySignal struct {
	cause  error
	status int
}

func (e *commandExitedBySignal) Error() string { return e.cause.Error() }
func (e *commandExitedBySignal) Unwrap() error { return e.cause }
func (e *commandExitedBySignal) ExitCode() int { return e.status }

func (p *OSCommands) Run(ctx context.Context, command Command) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(command.Path) {
		return fmt.Errorf("an absolute executable path is required: %q", command.Path)
	}
	dir := command.Dir
	if dir == "" {
		dir = p.directory
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("an absolute command directory is required: %q", dir)
	}
	cmd := exec.CommandContext(ctx, command.Path, command.Args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, p.environment...), "PWD="+dir)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = p.stdin, command.Stdout, command.Stderr
	// The compiler and other installer commands may start their own workers.
	// Cancel the command's private process group so an interrupted install
	// cannot leave those workers modifying the build or keeping output open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = errors.Join(err, ctxErr)
	}
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		if status, ok := exited.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return &commandExitedBySignal{cause: err, status: 128 + int(status.Signal())}
		}
	}
	return err
}
