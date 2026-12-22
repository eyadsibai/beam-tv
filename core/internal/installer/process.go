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

	"github.com/eyadsibai/beam-tv/core/internal/shared/proc"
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
	cmd := exec.Command(command.Path, command.Args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, p.environment...), "PWD="+dir)
	// Own the copied streams explicitly so their completion can be observed
	// before Wait releases the group's leader PID. Files remain direct.
	var streams commandStreams
	defer func() { streams.closeAll() }()
	var err error
	if cmd.Stdin, err = streams.input(p.stdin); err != nil {
		return err
	}
	if cmd.Stdout, err = streams.output(command.Stdout); err != nil {
		return err
	}
	if command.Stdout != nil && sameCommandWriter(command.Stdout, command.Stderr) {
		cmd.Stderr = cmd.Stdout
	} else if cmd.Stderr, err = streams.output(command.Stderr); err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = runInstallerCommand(ctx, cmd, streams)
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

const commandDrainDelay = 2 * time.Second

// commandStreams holds only the extra pipes needed for non-file streams. The
// child endpoints close after Start, and the other endpoints close when their
// copies finish or a bounded drain expires.
type commandStream struct {
	child, parent *os.File
	transfer      func() error
}

type commandStreams []commandStream

func (s *commandStreams) input(reader io.Reader) (io.Reader, error) {
	if _, direct := reader.(*os.File); reader == nil || direct {
		return reader, nil
	}
	child, parent, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	*s = append(*s, commandStream{child, parent, func() error {
		_, err := io.Copy(parent, reader)
		// An exited child can close stdin before all the input is sent.
		if e, ok := err.(*os.PathError); ok && e.Op == "write" && e.Path == parent.Name() && e.Err == syscall.EPIPE {
			return nil
		}
		return err
	}})
	return child, nil
}

func (s *commandStreams) output(writer io.Writer) (io.Writer, error) {
	if _, direct := writer.(*os.File); writer == nil || direct {
		return writer, nil
	}
	parent, child, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	*s = append(*s, commandStream{child, parent, func() error {
		_, err := io.Copy(writer, parent)
		return err
	}})
	return child, nil
}

// Compare the writers as os/exec does, including non-comparable values.
// Identical writers share a single pipe and do not race or reorder output.
func sameCommandWriter(a, b io.Writer) bool {
	defer func() { _ = recover() }()
	return a == b
}

func (s commandStreams) closeChildren() {
	for _, stream := range s {
		stream.child.Close()
	}
}

func (s commandStreams) closeParents() {
	for _, stream := range s {
		stream.parent.Close()
	}
}

func (s commandStreams) closeAll() {
	s.closeChildren()
	s.closeParents()
}

func (s commandStreams) copy() <-chan error {
	done := make(chan error, 1)
	if len(s) == 0 {
		done <- nil
		return done
	}
	results := make(chan error, len(s))
	for _, stream := range s {
		go func() {
			err := stream.transfer()
			stream.parent.Close()
			results <- err
		}()
	}
	go func() {
		var first error
		for range s {
			if err := <-results; first == nil {
				first = err
			}
		}
		done <- first
	}()
	return done
}

// runInstallerCommand never reaps the private group leader before it has
// finished signalling the group. A group number cannot be reused while the
// leader remains unreaped, even if an escaped worker retains copied output.
func runInstallerCommand(ctx context.Context, cmd *exec.Cmd, streams commandStreams) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	streams.closeChildren()
	copied := streams.copy()
	exited := make(chan error, 1)
	go func() { exited <- proc.WaitExit(cmd.Process.Pid, "command") }()
	var killed bool
	var killErr error
	killGroup := func() {
		if killed {
			return
		}
		killed = true
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			killErr = err
		}
		// The command may have joined a different process group. Stop the
		// original group for its workers and the still-owned leader itself,
		// without ever signalling the group it moved to.
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			killErr = errors.Join(killErr, err)
		}
	}
	var observeErr error
	select {
	case observeErr = <-exited:
	case <-ctx.Done():
		// If exit observation has already failed, ownership is uncertain.
		select {
		case observeErr = <-exited:
		default:
			killGroup()
			observeErr = <-exited
		}
	}
	if observeErr != nil {
		// No numeric group signal after a failed observation. ECHILD means
		// ownership is lost even for the leader itself.
		if !errors.Is(observeErr, syscall.ECHILD) {
			cmd.Process.Kill()
		}
		streams.closeParents()
		<-copied
		cmd.Wait()
		return fmt.Errorf("watching command exit: %w", observeErr)
	}
	interrupted := killed
	cancelled := ctx.Done()
	if interrupted {
		cancelled = nil
	}
	copyErr := drainInstallerStreams(cancelled, copied, streams, killGroup)
	// Every group signal has now happened. Wait can release the leader PID.
	if err := cmd.Wait(); err != nil {
		if killErr != nil {
			return errors.Join(err, killErr)
		}
		return err
	}
	if killErr != nil {
		return errors.Join(copyErr, killErr)
	}
	if copyErr != nil {
		return copyErr
	}
	if interrupted {
		return ctx.Err()
	}
	return nil
}

// The old WaitDelay allowed two seconds for inherited pipes to be closed.
// Preserve the bound and failure, but stop the owned group before Wait.
func drainInstallerStreams(cancelled <-chan struct{}, copied <-chan error, streams commandStreams, killGroup func()) error {
	select {
	case err := <-copied:
		return err
	default:
	}
	deadline := time.NewTimer(commandDrainDelay)
	defer deadline.Stop()
	select {
	case err := <-copied:
		return err
	case <-cancelled:
		select {
		case err := <-copied:
			return err
		default:
		}
		killGroup()
		select {
		case <-copied:
			return exec.ErrWaitDelay
		case <-deadline.C:
		}
	case <-deadline.C:
		select {
		case err := <-copied:
			return err
		default:
		}
		killGroup()
	}
	// Even a detached child may retain one of the pipes. Closing only our
	// endpoints bounds the inherited-pipe wait without signalling another group.
	streams.closeParents()
	<-copied
	return exec.ErrWaitDelay
}
