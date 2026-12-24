package proc

import (
	"errors"
	"os/exec"
	"runtime"
	"testing"
)

// WaitExit returns once the child has exited and leaves it to Cmd.Wait, which still gets
// its exit status: the PID stays reserved until then.
func TestWaitExitLeavesTheChildToWait(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	cmd := exec.Command(sh, "-c", "exit 3")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := WaitExit(cmd.Process.Pid, "test"); err != nil {
		t.Fatalf("WaitExit: %v", err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("Wait after WaitExit: %v, want exit status 3", err)
	}
}

// A process that isn't this one's child can't be waited for (Linux: ECHILD; on macOS a kqueue
// can't tell an exited child from one that's gone).
func TestWaitExitRefusesAnotherProcess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	cmd := exec.Command(sh, "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if err := WaitExit(cmd.Process.Pid, "test"); err == nil {
		t.Error("WaitExit of a reaped child returned nil")
	}
}
