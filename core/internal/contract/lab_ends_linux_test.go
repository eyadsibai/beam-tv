package contract

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What a run started ends with it, as soon as it has: a helper it left in the background,
// with its streams sent elsewhere, doesn't keep a port or send into the lab's next run.
func TestLab_ARunsHelperEndsWithIt(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t)
	r := n.Run(h, nil, "bash", "-c", "{ read -r x <'"+hang(t, h.Path("tmp", "hang"))+"'; } </dev/null >/dev/null 2>&1 & echo $!")
	pid, err := strconv.Atoi(strings.TrimSpace(r.Out))
	if r.Code != 0 || err != nil {
		t.Fatalf("a run in the lab: exit %d, %q", r.Code, r.Out)
	}
	// Killed, it may take a moment to be gone
	for end := time.Now().Add(5 * time.Second); running(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the helper (pid %d) outlived its run: %s", pid, cmdline(pid))
		}
	}
}

// A helper that keeps the run's output open fails the run soon after the run has ended,
// and is ended, without the run's whole limit.
func TestLab_ARunsHelperThatKeepsItsOutput(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t)
	start := time.Now()
	fifo := hang(t, h.Path("tmp", "hang"))
	said := failures(t, h, func(h *Home) { n.Run(h, nil, "bash", "-c", "read -r x <'"+fifo+"' & echo started") })
	if !strings.Contains(said, "left something running that kept its output") {
		t.Errorf("it said %q", said)
	}
	if took := time.Since(start); took > limit/3 {
		t.Errorf("it took %v", took)
	}
}

// A device's program that leaves something holding its output fails the run soon after the
// device is stopped, without waiting for that to end.
// A device that ends before it's ready says why, also when its stderr comes after its stdout
// has ended: the lab waits for all of it.
func TestLab_ADeviceThatEndsSaysWhy(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t)
	late := Device{IP: "192.0.2.9", Run: []string{"says-why-late"}, Ready: "ready"}
	said := failures(t, h, func(h *Home) { n.Run(h, []Device{late}, "bash", "-c", "true") })
	if !strings.Contains(said, `says-why-late ended before it said "ready": the reason it ended`) {
		t.Errorf("it said %q", said)
	}
}

func TestLab_ADevicesHelperThatKeepsItsOutput(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t)
	start := time.Now()
	leaves := Device{IP: "192.0.2.9", Run: []string{"leaves-one"}, Ready: "ready"}
	said := failures(t, h, func(h *Home) { n.Run(h, []Device{leaves}, "bash", "-c", "true") })
	if !strings.Contains(said, "its device at 192.0.2.9: leaves-one left something running that kept its output open") {
		t.Errorf("it said %q", said)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("it took %v", took)
	}
}

// The device above runs until it's stopped: one that ended by itself would leave the lab
// nothing to stop, and the test above would pass without the lab's part.
func TestLab_LeavesOneRunsUntilStopped(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	said, err := os.Create(filepath.Join(t.TempDir(), "stderr")) // a file: nothing copies it
	if err != nil {
		t.Fatal(err)
	}
	defer said.Close()
	c := &exec.Cmd{Path: exe, Args: []string{"leaves-one"}, Stderr: said}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Errorf("it said %q, want ready", line)
	}
	ended := make(chan struct{})
	go func() {
		c.Wait()
		close(ended)
	}()
	select {
	case <-ended:
		b, _ := os.ReadFile(said.Name())
		t.Errorf("it ended by itself: %q", b)
	case <-time.After(time.Second):
		c.Process.Kill()
		<-ended
	}
}

// A lab that isn't ready in time, as when ip never returns, is ended and fails its test.
func TestLab_NotReadyInTime(t *testing.T) {
	t.Parallel()
	Lab(t) // one can be made here at all
	hung := filepath.Join(t.TempDir(), "ip")
	if err := os.WriteFile(hung, []byte("#!/bin/sh\nread -r x <'"+hang(t, hung+".fifo")+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &recorder{TB: t}
	start := time.Now()
	done := make(chan *Network)
	go func() {
		var n *Network
		defer func() { done <- n }()
		n = startLab(r, "house", hung, 2*time.Second)
	}()
	var n *Network
	select {
	case n = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("still waiting for the lab after 30s")
	}
	said := r.end()
	if n != nil || !strings.Contains(said, "the lab wasn't ready in 2s") {
		t.Errorf("a lab whose ip hangs: %v, said %q", n, said)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("it took %v", took)
	}
}

// hang is a FIFO at path that nothing writes to: opening it to read waits for ever, with sh's
// read alone (a Nix build has no sleep where the lab looks, /usr/bin and /bin).
func hang(t *testing.T, path string) string {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// running is whether pid is there, and not just waiting to be reaped.
func running(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	_, after, _ := strings.Cut(string(b), ") ")
	return !strings.HasPrefix(after, "Z") && !strings.HasPrefix(after, "X")
}
