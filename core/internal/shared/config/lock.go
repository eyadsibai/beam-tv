package config

import (
	"context"
	"io"
	"math"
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
	last, _ := wanted(data)
	n := last + 1
	if f.Truncate(0) != nil {
		return 0
	}
	line := strconv.FormatInt(n, 10) + " " + strconv.Itoa(os.Getpid()) + " " + what + "\n"
	if _, err := f.WriteAt([]byte(line), 0); err != nil {
		return 0
	}
	return n
}

// AskedSince is whether a command asked after the one Want gave n, and is still there to
// do it: one killed while it waited doesn't count.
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
	last, pid := wanted(data)
	return n > 0 && last > n && (pid == 0 || alive(pid)) // 0: sent, or no pid noted
}

// Settled marks request n, when it's still the last one asked, as sent: its pid goes (0),
// so the commands that asked before it skip theirs even after it has exited.
func Settled(name string, n int64) {
	f, err := os.OpenFile(filepath.Join(StateDir(), name), os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer f.Close()
	if flockWait(f, syscall.LOCK_EX) != nil {
		return
	}
	data, _ := io.ReadAll(f)
	fields := strings.Fields(string(data))
	if last, _ := wanted(data); n <= 0 || last != n || len(fields) < 3 {
		return
	}
	if f.Truncate(0) == nil {
		f.WriteAt([]byte(strconv.FormatInt(n, 10)+" 0 "+fields[2]+"\n"), 0)
	}
}

// wanted is the want file's number and pid ("<n> <pid> <what>"): 0 for what isn't one, a
// pid of 0 when it has none (the "<n> <what>" of before).
func wanted(data []byte) (n, pid int64) {
	fields := strings.Fields(string(data))
	number := func(s string) int64 {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v < 0 {
			return 0
		}
		return v
	}
	if len(fields) == 0 {
		return 0, 0
	}
	if len(fields) >= 3 {
		pid = number(fields[1])
	}
	return number(fields[0]), pid
}

// alive is whether process pid is still there (another user's answers EPERM).
func alive(pid int64) bool {
	if pid <= 0 || pid > math.MaxInt32 {
		return false
	}
	err := syscall.Kill(int(pid), 0)
	return err == nil || err == syscall.EPERM
}

func flockWait(f *os.File, how int) error {
	for {
		if err := syscall.Flock(int(f.Fd()), how); err != syscall.EINTR {
			return err
		}
	}
}
