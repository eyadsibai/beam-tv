package mpris

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func newBridge(t *testing.T) *bridge {
	b := &bridge{o: Options{Stderr: io.Discard}}
	b.ctx, b.stop = context.WithCancel(context.Background())
	t.Cleanup(b.stop)
	return b
}

// gone waits for a process to be gone.
func gone(t *testing.T, pid int) {
	t.Helper()
	for range 100 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("process %d is still there", pid)
}

// A beam tv ... that hangs is killed, with what it started, not left to pile up.
func TestCommand_TooLong(t *testing.T) {
	b := newBridge(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	start := time.Now()
	code, err := b.command(300*time.Millisecond, "", io.Discard, io.Discard, "sh", "-c", `sleep 60 & echo $! >"$0"; wait`, pidFile)
	if err == nil || code != -1 || time.Since(start) > 5*time.Second {
		t.Fatalf("exit %d, %v, after %v", code, err, time.Since(start))
	}
	text, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
	if err != nil || pid <= 0 {
		t.Fatalf("the pid file has %q", text)
	}
	gone(t, pid)
}

// One that leaves its group can hold the output: it's given up on after reapWait.
func TestCommand_AChildThatLeftTheGroup(t *testing.T) {
	old := reapWait
	reapWait = 300 * time.Millisecond
	t.Cleanup(func() { reapWait = old })
	b := newBridge(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	var out, errs strings.Builder // errs: why it never started, if it didn't
	start := time.Now()
	// The child holds the output open, in a session of its own, which the kill doesn't reach
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(leaverEnv, pidFile) // this program again, as the child (TestMain)
	b.command(300*time.Millisecond, "", &out, &errs, "sh", "-c", `"$0" & sleep 60`, self)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
	// It's this test's to stop: it mustn't outlive it
	var pid int
	for range 100 {
		text, _ := os.ReadFile(pidFile)
		if pid, _ = strconv.Atoi(strings.TrimSpace(string(text))); pid > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid <= 0 {
		t.Fatalf("the child never said its pid; its stderr: %q", errs.String())
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Errorf("the child: %v", err)
	}
	gone(t, pid)
}

// When beam mpris ends, what it's running is killed, and not called a failure.
func TestCommand_TheEnd(t *testing.T) {
	b := newBridge(t)
	time.AfterFunc(200*time.Millisecond, b.stop)
	start := time.Now()
	b.spawn("sleep", "60")
	b.work.Wait()
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestCommand_Exits(t *testing.T) {
	b := newBridge(t)
	var out, errs strings.Builder
	if code, err := b.command(10*time.Second, "", &out, &errs, "sh", "-c", "echo hi; echo no >&2; exit 3"); code != 3 || err != nil ||
		out.String() != "hi\n" || errs.String() != "no\n" {
		t.Errorf("exit %d, %v, %q, %q", code, err, out.String(), errs.String())
	}
	if _, err := b.command(10*time.Second, "", io.Discard, io.Discard, "/nonexistent/beam"); err == nil {
		t.Error("a program that isn't there ran")
	}
}

// A command that fails is said on stderr and in the log, by its verb only in the log.
func TestSpawn_AFailure(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := newBridge(t)
	var stderr strings.Builder
	b.o.Stderr = &stderr
	b.spawn("sh", "-c", "echo 'cast: no such file: /home/u/secret.mkv' >&2; exit 1", "/home/u/secret.mkv")
	b.work.Wait()
	if !strings.HasPrefix(stderr.String(), "rimokon mpris: -c ") || !strings.HasSuffix(stderr.String(), " failed: cast: no such file: /home/u/secret.mkv\n") {
		t.Errorf("stderr %q", stderr.String())
	}
	log, _ := os.ReadFile(os.Getenv("XDG_STATE_HOME") + "/rimokon/beam.log")
	if !strings.Contains(string(log), "mpris WARN") || !strings.Contains(string(log), "sh -c: exit 1") {
		t.Errorf("log %q", log)
	}
}

func TestWhat(t *testing.T) {
	for argv, want := range map[string]string{"/usr/bin/beam tv pause": "beam tv", "/x/cast play /home/u/a.mkv": "cast play",
		"/x/cast": "cast", "/x/cast /home/u/a.mkv": "cast …"} {
		if got := what(strings.Fields(argv)); got != want {
			t.Errorf("what(%q) = %q", argv, got)
		}
	}
}
