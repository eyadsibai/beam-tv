//go:build linux || darwin

package demo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

const commandStopGrace = time.Second
const commandOutputLimit = 1 << 20

// ChildArgument is reserved for the authenticated internal process entry.
// The entry point must dispatch it before reading or logging normal settings.
const ChildArgument = "--rimokon-demo-child"

// Dispatch executes an already authorized tool using Rimokon's real entry point.
// It is supplied by cmd/rimokon, keeping the demo package independent of CLI
// dispatch. Input has already been checked and must be used as private stdin.
type Dispatch func(ctx context.Context, tool string, args []string, input string) int

type childRequest struct {
	Role  string
	Tool  string
	Args  []string
	Input string
}

func (r childRequest) validate(policy *demomode.Policy) error {
	if r.Role == "daemon" {
		if r.Tool == "cast" && slices.Equal(r.Args, []string{"daemon"}) && r.Input == "" {
			return nil
		}
		return errCommand
	}
	// The supervisor hands off only a policy-owned sample. Check the
	// private path exactly before reconstructing the prompt command.
	words := append([]string{r.Tool}, r.Args...)
	input := r.Input
	if (r.Tool == "cast" || len(r.Args) > 0 && r.Args[0] == "cast") && len(r.Args) >= 2 && r.Args[len(r.Args)-1] == "--stdin" {
		if !policy.AllowsMediaFile(input) {
			return errDemoMedia
		}
		words[len(words)-1], input = "sample.mp4", ""
	}
	a, err := authorize(words, input)
	if err != nil || a.Tool != r.Tool || !slices.Equal(a.Args, r.Args) {
		return errCommand
	}
	if r.Role == "terminal" && a.Terminal {
		return nil
	}
	if r.Role != "command" || a.Terminal {
		return errCommand
	}
	return nil
}

// RunChild authenticates its inherited control descriptor, independently
// checks the action and binds the media channel for the foreground daemon.
// It never dispatches arguments supplied on the child's command line.
func RunChild(dispatch Dispatch) int {
	control, err := acceptChild(os.NewFile(3, "demo-control"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer control.Close()
	request := control.request
	policy := demomode.Active()
	if err := request.validate(policy); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if request.Role == "daemon" {
		media, err := newMediaRegistrar(os.NewFile(4, "demo-media"))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer media.Close()
		if err := policy.AttachMediaRegistration(media); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	done := make(chan int, 1)
	go func() { done <- dispatch(control.Context(), request.Tool, request.Args, request.Input) }()
	select {
	case code := <-done:
		return code
	case <-control.Context().Done():
		timer := time.NewTimer(commandStopGrace)
		defer timer.Stop()
		select {
		case code := <-done:
			return code
		case <-timer.C:
			// A lost supervisor must also end a blocked child.
			if request.Role != "terminal" && syscall.Getpgrp() == os.Getpid() {
				syscall.Kill(-os.Getpid(), syscall.SIGKILL)
			}
			return 130
		}
	}
}

type supervisor struct {
	session    *Session
	executable string
	entry      []string
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	stopped    bool
	running    int
	children   sync.WaitGroup
	browser    *browser
	daemon     *daemon
}

func newSupervisor(ctx context.Context, session *Session, executable string, entry []string) (*supervisor, error) {
	if !filepath.IsAbs(executable) || session == nil || len(entry) == 0 {
		return nil, errors.New("invalid demo process entry")
	}
	ctx, cancel := context.WithCancel(ctx)
	return &supervisor{session: session, executable: executable, entry: slices.Clone(entry), ctx: ctx, cancel: cancel}, nil
}

func (s *supervisor) hasChildren() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running != 0
}

func (s *supervisor) Close() error {
	s.mu.Lock()
	s.stopped = true
	s.cancel()
	browser, daemon := s.browser, s.daemon
	s.mu.Unlock()
	s.children.Wait()
	var err error
	if browser != nil {
		<-browser.done
		err = browser.err
	}
	if daemon != nil {
		<-daemon.done
		err = errors.Join(err, daemon.err)
	}
	return err
}

func (s *supervisor) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.ctx.Err() != nil {
		return false
	}
	s.running++
	s.children.Add(1)
	return true
}

func (s *supervisor) end() {
	s.mu.Lock()
	s.running--
	s.mu.Unlock()
	s.children.Done()
}

// Execute is the bounded observer interface. Browser clients
// cannot launch another desktop application or take over the terminal.
func (s *supervisor) Execute(ctx context.Context, words []string, input string) (bool, string) {
	a, err := authorize(words, input)
	if err != nil || a.Terminal {
		return false, errCommand.Error()
	}
	out, diagnostic := &limitedOutput{}, &limitedOutput{}
	code, err := s.execute(ctx, a, nil, out, diagnostic)
	if err != nil {
		return false, err.Error()
	}
	if code == 0 {
		return true, strings.TrimSpace(out.String())
	}
	message := strings.TrimSpace(diagnostic.String())
	if message != "" {
		return false, message[strings.LastIndexByte(message, '\n')+1:]
	}
	return false, fmt.Sprintf("exit %d", code)
}

func (s *supervisor) execute(ctx context.Context, a action, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	if !s.begin() {
		return 1, errors.New("demo ended")
	}
	defer s.end()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	if a.Sample {
		a.Input = filepath.Join(s.session.profile.mediaDir(), "sample.mp4")
	}
	role := "command"
	if a.Terminal {
		role = "terminal"
	}
	return s.child(ctx, childRequest{Role: role, Tool: a.Tool, Args: a.Args, Input: a.Input}, stdin, stdout, stderr)
}

// child starts exactly the installed executable, with private files and
// environment. Closing the control link asks it to stop; a bounded grace then
// terminates the process group it owns (or just the foreground terminal child).
func (s *supervisor) child(ctx context.Context, request childRequest, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	if err := request.validate(s.session.policy); err != nil {
		return 2, err
	}
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	link, fd, err := s.session.childLink()
	if err != nil {
		return 1, err
	}
	defer link.Close()
	defer fd.Close()
	link.manifest.Request = request
	s.mu.Lock()
	if request.Role != "daemon" && s.daemon != nil {
		link.manifest.CasterPID = s.daemon.pid
	}
	s.mu.Unlock()
	cmd := exec.Command(s.executable, s.entry...)
	cmd.Dir = s.session.profile.root
	cmd.Env = s.session.profile.environment(os.Environ())
	cmd.ExtraFiles = []*os.File{fd}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	group := request.Role != "terminal"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: group}
	cmd.WaitDelay = commandStopGrace
	var bridge *mediaBridge
	if request.Role == "daemon" {
		var mediaFD *os.File
		bridge, mediaFD, err = newMediaBridge(s.session.policy)
		if err != nil {
			return 1, err
		}
		defer bridge.Close()
		defer mediaFD.Close()
		cmd.ExtraFiles = append(cmd.ExtraFiles, mediaFD)
	}
	if err := cmd.Start(); err != nil {
		return 1, errors.New("cannot start demo child")
	}
	if request.Role == "daemon" {
		s.mu.Lock()
		if s.daemon != nil {
			s.daemon.pid = cmd.Process.Pid
		}
		s.mu.Unlock()
	}
	for _, file := range cmd.ExtraFiles {
		file.Close()
	}
	var bridgeDone chan error
	if bridge != nil {
		bridgeDone = make(chan error, 1)
		go func() { bridgeDone <- bridge.Serve(ctx) }()
		defer func() { bridge.Close(); <-bridgeDone }()
	}
	// Cancel a blocked handshake promptly as well as an executing child.
	stop := context.AfterFunc(ctx, func() { link.Close() })
	defer stop()
	handshakeErr := link.handshake()
	exited := observeOwned(cmd)
	if handshakeErr == nil {
		select {
		case observed := <-exited:
			return reapOwned(cmd, group, observed)
		case <-ctx.Done():
		}
	}
	link.Close()
	observed, signalErr := stopOwned(cmd, group, exited, commandStopGrace+250*time.Millisecond)
	code, waitErr := reapOwned(cmd, group, observed)
	if err := errors.Join(signalErr, waitErr); err != nil {
		return 1, err
	}
	if ctx.Err() != nil {
		return 1, ctx.Err()
	}
	if handshakeErr != nil {
		return 1, handshakeErr
	}
	return code, nil
}

func childExit(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 1, errors.New("demo child did not finish cleanly")
}

// The observer never stores an unbounded child stdout/stderr response. Keep
// draining after reaching the limit so success does not depend on output size.
type limitedOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *limitedOutput) Write(data []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := min(len(data), commandOutputLimit-o.buf.Len())
	o.buf.Write(data[:n])
	return len(data), nil
}
func (o *limitedOutput) String() string { o.mu.Lock(); defer o.mu.Unlock(); return o.buf.String() }
