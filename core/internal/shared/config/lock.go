package config

import (
	"context"
	"errors"
	"fmt"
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

// lockWant holds the accepted intent file's lock. Reservations share it so
// allocating a sequence and promoting it cannot interleave with another Want.
func lockWant(name string, create bool) (*os.File, []byte, error) {
	d := StateDir()
	flags := os.O_RDWR
	if create {
		if err := os.MkdirAll(d, 0o777); err != nil {
			return nil, nil, err
		}
		flags |= os.O_CREATE
	}
	f, err := os.OpenFile(filepath.Join(d, name), flags, 0o666)
	if err != nil {
		return nil, nil, err
	}
	if err := flockWait(f, syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, data, nil
}

// The sequence sidecar is only a high-water mark, never an admitted intent.
// Replacing it atomically leaves an earlier accepted .want untouched even
// when a process dies while reserving its place.
func wantSequence(name string) (int64, error) {
	data, err := os.ReadFile(filepath.Join(StateDir(), name+".seq"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("invalid mute request sequence")
	}
	return n, nil
}

func nextWant(name string, data []byte) (int64, error) {
	last, _ := wanted(data)
	reserved, err := wantSequence(name)
	if err != nil {
		return 0, err
	}
	latest := max(last, reserved)
	if latest == math.MaxInt64 {
		return 0, errors.New("mute request sequence exhausted")
	}
	return latest + 1, nil
}

func writeWant(f *os.File, n int64, what string) error {
	line := strconv.FormatInt(n, 10) + " " + strconv.Itoa(os.Getpid()) + " " + what + "\n"
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.WriteAt([]byte(line), 0)
	return err
}

// Want immediately admits a command. Older commands see it in AskedSince.
// A failure to note the intent returns zero, as before.
func Want(name, what string) int64 {
	f, data, err := lockWant(name, true)
	if err != nil {
		return 0
	}
	defer f.Close()
	n, err := nextWant(name, data)
	if err != nil || writeWant(f, n, what) != nil {
		return 0
	}
	return n
}

// ReserveWant gives a request its place in order without admitting it.
// A discarded or interrupted reservation never supersedes an admitted one.
func ReserveWant(name string) int64 {
	f, data, err := lockWant(name, true)
	if err != nil {
		return 0
	}
	defer f.Close()
	n, err := nextWant(name, data)
	if err != nil {
		return 0
	}
	path := filepath.Join(StateDir(), name+".seq")
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".")
	if err != nil {
		return 0
	}
	defer os.Remove(tmp.Name())
	_, err = fmt.Fprintln(tmp, n)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil || rename(tmp.Name(), path) != nil {
		return 0
	}
	return n
}

// AdmitWant promotes an authorized reservation unless a newer admitted
// request is still live or has already been sent. The check and promotion
// take place under the same file lock. A failed reservation retains Want's
// best-effort behavior (zero means no intent recorded).
func AdmitWant(name, what string, n int64) (bool, error) {
	if n == 0 {
		return true, nil
	}
	f, data, err := lockWant(name, false)
	if err != nil {
		return false, err
	}
	defer f.Close()
	last, pid := wanted(data)
	if last >= n && (pid == 0 || alive(pid)) {
		return false, nil
	}
	reserved, err := wantSequence(name)
	if err != nil {
		return false, err
	}
	if n > reserved {
		return false, errors.New("mute request reservation is no longer available")
	}
	if err := writeWant(f, n, what); err != nil {
		return false, err
	}
	return true, nil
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
