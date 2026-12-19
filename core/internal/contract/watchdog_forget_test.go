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

func watchdogEcho([]string) int {
	if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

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
	// Use our own echo program, whose argv[0] can select its role independently of
	// the executable filename. Some coreutils select their command from that name.
	// The unusual filename exercises the Linux /proc stat parser's comm field.
	probe := filepath.Join(outside, "watch (group) )")
	if err := os.Symlink(run.self, probe); err != nil {
		t.Fatal(err)
	}
	type child struct {
		cmd    *exec.Cmd
		in     io.WriteCloser
		out    *os.File
		reader *bufio.Reader
		stderr output
		waited bool
		since  string
	}
	reap := func(c *child) error {
		c.waited = true
		return c.cmd.Wait()
	}
	// The echo proves the owned process has reached its program before its identity
	// is read, and later that the same process survived the watchdog sweep.
	ask := func(c *child, text string) {
		if _, err := io.WriteString(c.in, text); err != nil {
			c.cmd.Process.Kill()
			t.Fatalf("watchdog probe write %q: %v, exit %v, stderr %q", text, err, reap(c), c.stderr.String())
		}
		if err := c.out.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatal(err)
		}
		line, err := c.reader.ReadString('\n')
		if err != nil || line != text {
			c.cmd.Process.Kill()
			t.Fatalf("watchdog probe echo %q, want %q: %v, exit %v, stderr %q", line, text, err, reap(c), c.stderr.String())
		}
	}
	start := func() *child {
		cmd := exec.Command(probe)
		cmd.Args = []string{"watchdog-echo"}
		cmd.Env = append(os.Environ(), "HOME="+outside)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { in.Close() })
		out, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { out.Close() })
		defer writer.Close()
		c := &child{cmd: cmd, in: in, out: out, reader: bufio.NewReader(out)}
		cmd.Stdout, cmd.Stderr = writer, &c.stderr
		began := time.Now()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		// Keep the leader unreaped until after the sweep, so its PID cannot become
		// another process's identity even if the probe dies unexpectedly.
		t.Cleanup(func() {
			if !c.waited {
				cmd.Process.Kill()
				reap(c)
			}
		})
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		ask(c, "ready\n")
		if !wait(2*time.Second, func() bool {
			c.since = startTime(cmd.Process.Pid)
			return c.since != ""
		}) {
			cmd.Process.Kill()
			t.Fatalf("watchdog probe's start time is unavailable: exit %v, stderr %q", reap(c), c.stderr.String())
		}
		if runtime.GOOS == "linux" {
			comm, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", cmd.Process.Pid))
			if err != nil || strings.TrimSuffix(string(comm), "\n") != filepath.Base(probe) {
				t.Fatalf("watchdog probe's comm %q, want %q: %v", comm, filepath.Base(probe), err)
			}
			since := sinceStart(cmd.Process.Pid)
			if since < 0 || since > time.Since(began)+time.Second {
				t.Fatalf("the newly started child is reported to be %v old", since)
			}
		}
		return c
	}
	forgotten := start()
	registered := start()
	stale := start()
	text := fmt.Sprintf("+ %d %s\n- %d\n+ %d %s\n+ %d %s\n", forgotten.cmd.Process.Pid, forgotten.since, forgotten.cmd.Process.Pid, registered.cmd.Process.Pid, registered.since, stale.cmd.Process.Pid, "stale "+stale.since)
	watch(root, strings.NewReader(text))
	if err := registered.out.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := registered.reader.ReadByte(); err != io.EOF {
		t.Fatalf("the registered group wasn't killed: %v", err)
	}
	if err := reap(registered); err != nil {
		if e, ok := err.(*exec.ExitError); !ok || e.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Errorf("registered group ended with %v", err)
		}
	} else {
		t.Error("registered group exited normally")
	}
	// Both unowned children must still respond after the completed watchdog sweep.
	for name, c := range map[string]*child{"forgotten": forgotten, "stale": stale} {
		ask(c, name+" alive\n")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the watched root wasn't removed: %v", err)
	}
}

// stopWithWatchdogMessages exercises the actual Process stop path and observes the
// real watchdog pipe, forwarding every message. The process must have been reaped.
func stopWithWatchdogMessages(t *testing.T) (int, string) {
	t.Helper()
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
	return p.PID(), told.String()
}
