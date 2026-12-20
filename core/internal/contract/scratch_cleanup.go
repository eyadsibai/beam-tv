//go:build linux || darwin

package contract

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// ScratchWatchdog is the existing test-home cleanup process for a separate
// test-only acceptance executable. The caller creates and validates its own
// private scratch directory before handing it to the watchdog.
type ScratchWatchdog struct{ w *watchdog }

// StartScratchWatchdog re-enters this executable with the requested child
// name, never an executable from PATH or a caller-selected different binary.
func StartScratchWatchdog(self, name, root string, env []string) (*ScratchWatchdog, error) {
	current, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(self) || filepath.Base(name) != name || name == "" || !filepath.IsAbs(root) {
		return nil, errors.New("scratch watchdog needs its own executable, child name and absolute scratch path")
	}
	actual, err := os.Stat(current)
	if err != nil {
		return nil, err
	}
	passed, err := os.Stat(self)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(actual, passed) {
		return nil, errors.New("scratch watchdog executable is not this executable")
	}
	cmd := exec.Command(current)
	cmd.Args = []string{name, root}
	cmd.Env = append(env, psOverride+"="+os.Getenv(psOverride))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	ready, err := cmd.StdoutPipe()
	if err != nil {
		pipe.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		pipe.Close()
		ready.Close()
		return nil, err
	}
	// No profile may be read until the child has validated its private root.
	line := make(chan string, 1)
	go func() {
		text, _ := bufio.NewReader(io.LimitReader(ready, 7)).ReadString('\n')
		line <- text
	}()
	var text string
	select {
	case text = <-line:
	case <-time.After(10 * time.Second):
	}
	ready.Close()
	if text != "ready\n" {
		pipe.Close()
		cmd.Process.Kill()
		cmd.Wait()
		return nil, errors.New("scratch watchdog did not confirm readiness")
	}
	return &ScratchWatchdog{w: &watchdog{pipe: pipe, cmd: cmd}}, nil
}

// Started registers the identity already verified by the journey supervisor.
// Looking it up again could lose the registration on a transient ps failure.
func (w *ScratchWatchdog) Started(pid int, since string) {
	if since != "" {
		w.w.tell("+ %d %s", pid, since)
	}
}
func (w *ScratchWatchdog) Stopped(pid int) { w.w.stopped(pid) }

func (w *ScratchWatchdog) Finish() error {
	return errors.Join(w.w.pipe.Close(), w.w.cmd.Wait())
}

// WatchScratch runs in the cleanup child after its caller has independently
// validated the private scratch directory. It shares the contract cleanup
// mechanism and checks that the directory was removed. On Linux it also
// verifies that no process has HOME in that directory. On Darwin the
// watchdog can identify only registered process groups whose leaders still
// exist; independently detached descendants or ones outliving their leaders
// cannot be verified by the HOME scan.
func WatchScratch(root string, pipe io.Reader) error {
	watch(root, pipe)
	_, err := os.Lstat(root)
	if !os.IsNotExist(err) {
		return fmt.Errorf("scratch cleanup did not remove its directory: %v", err)
	}
	if runtime.GOOS == "linux" && len(homed(root)) != 0 {
		return errors.New("scratch cleanup left processes running")
	}
	return nil
}

// OpenTestPTY is the contract harness's native pseudo-terminal allocation,
// also used by the explicit directed acceptance tests.
func OpenTestPTY() (master, tty *os.File, err error) { return openPTY() }
