package config

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// LockState holds the lock file state/beam/<name> (which the Python tools take too) until
// the returned function is called. It waits its turn until ctx is done, then gives up
// with ctx's error.
func LockState(ctx context.Context, name string) (func(), error) {
	d := StateDir()
	if err := os.MkdirAll(d, 0o777); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(d, name), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o666)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			f.Close()
			return nil, err
		}
		t := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			f.Close()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}

// Want notes what a command wants in state/beam/<name> ("<n> <what>", n one more than the
// last; the Python tools keep the same file) and returns n: of the commands waiting for a
// lock, the one that asked last decides (AskedSince). 0 when it can't be noted.
func Want(name, what string) int64 {
	d := StateDir()
	if os.MkdirAll(d, 0o777) != nil {
		return 0
	}
	f, err := os.OpenFile(filepath.Join(d, name), os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		return 0
	}
	defer f.Close()
	if flockWait(f, syscall.LOCK_EX) != nil {
		return 0
	}
	data, _ := io.ReadAll(f)
	n := wanted(data) + 1
	if f.Truncate(0) != nil {
		return 0
	}
	if _, err := f.WriteAt([]byte(strconv.FormatInt(n, 10)+" "+what+"\n"), 0); err != nil {
		return 0
	}
	return n
}

// AskedSince is whether a command asked after the one Want gave n.
func AskedSince(name string, n int64) bool {
	f, err := os.Open(filepath.Join(StateDir(), name))
	if err != nil {
		return false
	}
	defer f.Close()
	if flockWait(f, syscall.LOCK_SH) != nil {
		return false
	}
	data, _ := io.ReadAll(f)
	return n > 0 && wanted(data) > n
}

func wanted(data []byte) int64 {
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0
	}
	n, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func flockWait(f *os.File, how int) error {
	for {
		if err := syscall.Flock(int(f.Fd()), how); err != syscall.EINTR {
			return err
		}
	}
}
