//go:build linux || darwin

package contract

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A forgotten group doesn't belong to the watchdog anymore. The stand-ins' HOME is outside
// the watched root, but still in this test run's own scratch folder, so the Linux HOME sweep
// cannot hide a bad registration or forgotten-group failure.
func TestWatch_ForgottenGroupIsLeftAlone(t *testing.T) {
	root, err := os.MkdirTemp(run.root, "watched-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	outside, err := os.MkdirTemp(run.root, "forgotten-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(outside) })
	type child struct {
		cmd   *exec.Cmd
		in    io.WriteCloser
		out   io.ReadCloser
		ended <-chan error
	}
	start := func() child {
		cmd := exec.Command("cat")
		cmd.Env = append(os.Environ(), "HOME="+outside)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { in.Close() })
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { out.Close() })
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait(); close(ended) }()
		t.Cleanup(func() {
			cmd.Process.Kill()
			<-ended
		})
		return child{cmd, in, out, ended}
	}
	forgotten := start()
	registered := start()
	first, second := startTime(forgotten.cmd.Process.Pid), startTime(registered.cmd.Process.Pid)
	if first == "" || second == "" {
		t.Fatal("cat's start time is unavailable")
	}
	text := fmt.Sprintf("+ %d %s\n- %d\n+ %d %s\n", forgotten.cmd.Process.Pid, first, forgotten.cmd.Process.Pid, registered.cmd.Process.Pid, second)
	watch(root, strings.NewReader(text))
	select {
	case err := <-registered.ended:
		if e, ok := err.(*exec.ExitError); !ok || e.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Errorf("registered group ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the registered group wasn't killed")
	}
	// The forgotten child must still respond after the completed watchdog sweep.
	if _, err := io.WriteString(forgotten.in, "alive\n"); err != nil {
		t.Fatalf("forgotten group isn't alive: %v", err)
	}
	answer := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(forgotten.out).ReadString('\n'); answer <- line }()
	select {
	case line := <-answer:
		if line != "alive\n" {
			t.Fatalf("forgotten group didn't answer: %q", line)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("forgotten group wasn't left running")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the watched root wasn't removed: %v", err)
	}
}

// On systems using group registrations, the actual Process stop path must report that its
// reaped group is no longer owned. Observe the real watchdog pipe, forwarding every message.
func TestProcessStopForgetsGroup(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("Linux's watchdog finds processes by HOME")
	}
	h := New(t)
	var told output
	w := run.watchdog
	w.mu.Lock()
	pipe := w.pipe
	w.pipe = struct {
		io.Writer
		io.Closer
	}{io.MultiWriter(pipe, &told), pipe}
	w.mu.Unlock()
	defer func() { w.mu.Lock(); w.pipe = pipe; w.mu.Unlock() }()
	p := h.Program("sleep", "120")
	p.stop()
	p.Wait().Want(-int(syscall.SIGKILL), "", "")
	lines := strings.Split(strings.TrimSuffix(told.String(), "\n"), "\n")
	start := fmt.Sprintf("+ %d ", p.PID())
	stop := fmt.Sprintf("- %d", p.PID())
	if len(lines) != 2 || !strings.HasPrefix(lines[0], start) || len(lines[0]) <= len(start) || lines[1] != stop {
		t.Errorf("watchdog messages %q, want %q with start time then %q", lines, start, stop)
	}
}
