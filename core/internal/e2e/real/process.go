//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

const maxOutput = 1 << 20
const stopTimeout = 10 * time.Second

type Result struct {
	Code     int
	Out, Err string
}

type limitedOutput struct {
	mu        sync.Mutex
	b         bytes.Buffer
	truncated bool
}

func (o *limitedOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := min(len(p), maxOutput-o.b.Len())
	o.b.Write(p[:n])
	o.truncated = o.truncated || n != len(p)
	return len(p), nil
}

func (o *limitedOutput) text() (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String(), o.truncated
}

type processSet struct {
	root    string
	watcher *contract.ScratchWatchdog
	mu      sync.Mutex
	active  map[*child]struct{}
}

func newProcessSet(root string, w *contract.ScratchWatchdog) *processSet {
	return &processSet{root: root, watcher: w, active: map[*child]struct{}{}}
}

type child struct {
	set         *processSet
	cmd         *exec.Cmd
	identity    string
	input       io.WriteCloser
	out, stderr limitedOutput
	ended       chan struct{}
	waitErr     error
}

type childIO struct {
	in, out, stderr *os.File
	keepInput       bool
	terminal        bool
}

// start holds the registration lock across the spawn. Once the journey's
// context has been canceled no later journey can start, and the final
// restore's stop pass sees the children which started before cancellation.
func (s *processSet) start(ctx context.Context, argv, env []string, streams childIO) (*child, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p := &child{set: s, ended: make(chan struct{})}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = s.root
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if streams.terminal {
		cmd.SysProcAttr.Setctty = true
		cmd.SysProcAttr.Ctty = 0
	}
	cmd.WaitDelay = stopTimeout
	cmd.Stdout, cmd.Stderr = &p.out, &p.stderr
	if streams.out != nil {
		cmd.Stdout = streams.out
	}
	if streams.stderr != nil {
		cmd.Stderr = streams.stderr
	}
	if streams.in != nil {
		cmd.Stdin = streams.in
	} else if streams.keepInput {
		var err error
		p.input, err = cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
	}
	p.cmd = cmd
	if err := cmd.Start(); err != nil {
		if p.input != nil {
			p.input.Close()
		}
		return nil, err
	}
	p.identity = processIdentity(cmd.Process.Pid)
	if p.identity == "" && cmd.Process.Signal(syscall.Signal(0)) == nil {
		// A child whose identity cannot be established is not allowed to
		// enter a journey. The cleanup watcher also knows its scratch HOME.
		cmd.Process.Kill()
		cmd.Wait()
		return nil, errors.New("could not identify the new journey process")
	}
	s.active[p] = struct{}{}
	s.watcher.Started(cmd.Process.Pid)
	go func() {
		err := cmd.Wait()
		s.mu.Lock()
		p.waitErr = err
		delete(s.active, p)
		s.watcher.Stopped(cmd.Process.Pid)
		close(p.ended)
		s.mu.Unlock()
	}()
	return p, nil
}

// processIdentity distinguishes the leader from a later process reusing its
// number. Linux's start tick is precise; Darwin has the same ps start-time
// check as the existing cleanup harness.
func processIdentity(pid int) string {
	if runtime.GOOS == "linux" {
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		i := bytes.LastIndexByte(stat, ')')
		if err != nil || i < 0 {
			return ""
		}
		fields := strings.Fields(string(stat[i+1:]))
		if len(fields) < 20 {
			return ""
		}
		return fields[19]
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (p *child) isEnded() bool {
	select {
	case <-p.ended:
		return true
	default:
		return false
	}
}

func (p *child) closeInput() {
	if p.input != nil {
		p.input.Close()
	}
}

func (p *child) output() string {
	out, _ := p.out.text()
	return out
}

// killGroup checks the tracked leader's identity immediately before
// signaling its own session group. Do not signal an unidentifiable or
// different process.
func (p *child) killGroup() error {
	s := p.set
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.active[p]; !ok {
		return nil
	}
	pid := p.cmd.Process.Pid
	if p.cmd.Process.Signal(syscall.Signal(0)) != nil {
		return nil
	}
	if p.identity == "" || processIdentity(pid) != p.identity {
		return errors.New("refused to signal a journey group whose identity changed")
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	if pgid != pid {
		return errors.New("refused to signal a journey which no longer leads its group")
	}
	if err = syscall.Kill(-pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func (p *child) stop() error {
	p.closeInput()
	killErr := p.killGroup()
	timer := time.NewTimer(stopTimeout)
	defer timer.Stop()
	select {
	case <-p.ended:
		return killErr
	case <-timer.C:
		return errors.Join(killErr, errors.New("a journey process did not stop within ten seconds"))
	}
}

func (s *processSet) stopAll() error {
	s.mu.Lock()
	children := make([]*child, 0, len(s.active))
	for p := range s.active {
		children = append(children, p)
	}
	s.mu.Unlock()
	var failed []error
	// Signal them all before waiting for any one stubborn group.
	for _, p := range children {
		p.closeInput()
		failed = append(failed, p.killGroup())
	}
	for _, p := range children {
		timer := time.NewTimer(stopTimeout)
		select {
		case <-p.ended:
		case <-timer.C:
			failed = append(failed, errors.New("a journey group did not stop"))
		}
		timer.Stop()
	}
	return errors.Join(failed...)
}

func (p *child) wait(ctx context.Context) (Result, error) {
	select {
	case <-p.ended:
	case <-ctx.Done():
		return Result{}, errors.Join(ctx.Err(), p.stop())
	}
	out, ourTooLong := p.out.text()
	stderr, errTooLong := p.stderr.text()
	if ourTooLong || errTooLong {
		return Result{}, errors.New("a journey command produced excessive output")
	}
	result := Result{Out: out, Err: stderr}
	if p.waitErr == nil {
		return result, nil
	}
	var exit *exec.ExitError
	if !errors.As(p.waitErr, &exit) {
		return result, p.waitErr
	}
	result.Code = exit.ExitCode()
	if status, ok := exit.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		result.Code = -int(status.Signal())
	}
	return result, nil
}

func environment(values map[string]string) []string {
	env := make([]string, 0, len(values))
	for name, value := range values {
		env = append(env, name+"="+value)
	}
	return env
}
