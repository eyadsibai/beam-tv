//go:build linux || darwin

package contract

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A forgotten group or a group whose registered start time is stale doesn't belong to the
// watchdog anymore. The stand-ins' HOME is outside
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
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the Linux /proc stat parser with spaces and parentheses in comm.
	probe := filepath.Join(outside, "cat (group) )")
	if err := os.Symlink(cat, probe); err != nil {
		t.Fatal(err)
	}
	type child struct {
		cmd   *exec.Cmd
		in    io.WriteCloser
		out   io.ReadCloser
		ended <-chan error
	}
	start := func() child {
		cmd := exec.Command(probe)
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
		began := time.Now()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait(); close(ended) }()
		t.Cleanup(func() {
			cmd.Process.Kill()
			<-ended
		})
		if runtime.GOOS == "linux" {
			since := sinceStart(cmd.Process.Pid)
			if since < 0 || since > time.Since(began)+time.Second {
				t.Fatalf("the newly started child is reported to be %v old", since)
			}
		}
		return child{cmd, in, out, ended}
	}
	forgotten := start()
	registered := start()
	stale := start()
	first, second, third := startTime(forgotten.cmd.Process.Pid), startTime(registered.cmd.Process.Pid), startTime(stale.cmd.Process.Pid)
	if first == "" || second == "" || third == "" {
		t.Fatal("cat's start time is unavailable")
	}
	text := fmt.Sprintf("+ %d %s\n- %d\n+ %d %s\n+ %d %s\n", forgotten.cmd.Process.Pid, first, forgotten.cmd.Process.Pid, registered.cmd.Process.Pid, second, stale.cmd.Process.Pid, "stale "+third)
	watch(root, strings.NewReader(text))
	select {
	case err := <-registered.ended:
		if e, ok := err.(*exec.ExitError); !ok || e.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Errorf("registered group ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the registered group wasn't killed")
	}
	// Both unowned children must still respond after the completed watchdog sweep.
	for name, c := range map[string]child{"forgotten": forgotten, "stale": stale} {
		if _, err := io.WriteString(c.in, "alive\n"); err != nil {
			t.Fatalf("%s group isn't alive: %v", name, err)
		}
		answer := make(chan string, 1)
		go func() { line, _ := bufio.NewReader(c.out).ReadString('\n'); answer <- line }()
		select {
		case line := <-answer:
			if line != "alive\n" {
				t.Fatalf("%s group didn't answer: %q", name, line)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s group wasn't left running", name)
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the watched root wasn't removed: %v", err)
	}
}

// The actual Process stop path must reap the process and, where group registrations are
// used, report that its group is no longer owned. Observe the real watchdog pipe,
// forwarding every message.
func TestProcessStopForgetsGroup(t *testing.T) {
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
	messages := told.String()
	if runtime.GOOS == "linux" {
		// Linux's watchdog finds processes by HOME and does not register groups.
		if messages != "" {
			t.Errorf("unexpected watchdog group messages: %q", messages)
		}
		return
	}
	lines := strings.Split(strings.TrimSuffix(messages, "\n"), "\n")
	start := fmt.Sprintf("+ %d ", p.PID())
	stop := fmt.Sprintf("- %d", p.PID())
	if len(lines) != 2 || !strings.HasPrefix(lines[0], start) || len(lines[0]) <= len(start) || lines[1] != stop {
		t.Errorf("watchdog messages %q, want %q with start time then %q", lines, start, stop)
	}
}
