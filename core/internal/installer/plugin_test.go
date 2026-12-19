package installer

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The archive inventory includes symlinks. A plugin input pointing at a
// named pipe must be rejected without waiting for a writer. A nonblocking
// writer probe also releases the old blocking reader, so the red test can
// finish without leaving a goroutine stuck.
func TestCopyRejectsNamedPipeBeforeOpening(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	symlink(t, pipe, link)
	output := filepath.Join(dir, "output")
	done := make(chan error, 1)
	go func() { done <- copyFile(link, output) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("copy unexpectedly accepted a named pipe")
			}
			wantAbsent(t, output)
			return
		default:
		}
		fd, err := syscall.Open(pipe, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			_ = syscall.Close(fd)
			select {
			case err := <-done:
				if err == nil {
					t.Error("copy unexpectedly accepted a named pipe")
				}
			case <-time.After(time.Second):
				t.Error("copy did not finish after releasing the named pipe")
			}
			t.Fatal("copy opened the named pipe for reading before rejecting it")
		}
		if !errors.Is(err, syscall.ENXIO) && !errors.Is(err, syscall.EINTR) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	// Both supported platforms let a read/write open release a reader. Do
	// not leave the test goroutine blocked on an unexpected slow scheduler.
	fd, err := syscall.Open(pipe, syscall.O_RDWR|syscall.O_NONBLOCK, 0)
	if err == nil {
		defer syscall.Close(fd)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Errorf("copy left an output file: %v", err)
	}
	t.Fatal("copy did not reject the named pipe promptly")
}
