package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// The Darwin Nix check has ps but not pgrep. Enumerate the actual owned
// process group with a PATH containing only ps, and exclude every other group.
func TestPSGroupWithoutPgrep(t *testing.T) {
	ps, err := exec.LookPath("ps")
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir()
	if err := os.Symlink(ps, filepath.Join(path, "ps")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", path)
	cmd := exec.Command("/bin/sh", "-c", "read ignored")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	if pids := psGroup(t, cmd.Process.Pid); !slices.Equal(pids, []int{cmd.Process.Pid}) {
		t.Errorf("process group %d: got %v, want only its own process", cmd.Process.Pid, pids)
	}
}
