package rimokonlog

import (
	"os"
	"path/filepath"
	"testing"
)

// The file can be opened but its write fails (the kernel's /dev/full gives ENOSPC).
func TestLogWriteFailureDoesNotBreakTheCaller(t *testing.T) {
	sandbox(t)
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skipf("the virtual /dev/full is unavailable: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/full", Path()); err != nil {
		t.Fatal(err)
	}
	Log("lgtv", "ERROR", "disk full")
	if got, err := os.Readlink(Path()); err != nil || got != "/dev/full" {
		t.Fatalf("the failing log target was replaced: %q, %v", got, err)
	}
}
