// Package runtime is where Beam keeps its sockets, locks and scratch files: a private
// folder per tool, made and checked as tvcommon.runtime_dir makes it, and a lock on a file
// there that the Python tools take too (cectv's adapter lock), so a Python tool and the Go
// beam exclude each other while both are installed.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"syscall"
	"time"
)

// RefusedError is a folder Dir or PrivateDir won't use: someone else could have made it,
// or could plant files in it. Its message is tvcommon.private_dir's, after "<tool>: ".
type RefusedError struct {
	Path string
	Why  string // "it isn't a directory", "another user owns it", "other users can write to it"
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("won't use %s: %s. Remove it, or set XDG_RUNTIME_DIR.", e.Path, e.Why)
}

// PrivateDir makes sure path is a folder only this user can use, creating it 0700 (and the
// folders above it, as the umask allows), as tvcommon.private_dir does. It refuses (a
// *RefusedError) a symlink, a file, a folder another user owns and one others can write
// to; one of ours that others can only read becomes 0700.
func PrivateDir(path string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return "", err
	}
	// Mkdir, not MkdirAll: a file or a dangling link there is refused below, not followed
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	why := ""
	switch sys, _ := st.Sys().(*syscall.Stat_t); {
	case !st.IsDir():
		why = "it isn't a directory"
	case sys != nil && int(sys.Uid) != os.Getuid():
		why = "another user owns it"
	case st.Mode().Perm()&0o022 != 0:
		why = "other users can write to it"
	}
	if why != "" {
		return "", &RefusedError{Path: path, Why: why}
	}
	if st.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o700); err != nil {
			return "", err
		}
	}
	return path, nil
}

// Dir is a tool's private folder, $XDG_RUNTIME_DIR/<name>, made if it isn't there, as
// tvcommon.runtime_dir("<name>") is. Without XDG_RUNTIME_DIR (always on macOS; ssh and
// cron on Linux) it's under this user's own temp folder on macOS, and under
// /tmp/<name>-<uid> elsewhere, checked so that another user can't have made it first.
func Dir(name string) (string, error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" && goruntime.GOOS == "darwin" {
		if tmp := tempDir(); tmp != "" {
			if st, err := os.Stat(tmp); err == nil && ownedBy(st, os.Getuid()) && st.Mode().Perm()&0o022 == 0 {
				base = tmp
			}
		}
	}
	if base == "" {
		var err error
		if base, err = PrivateDir("/tmp/" + name + "-" + strconv.Itoa(os.Getuid())); err != nil {
			return "", err
		}
	}
	return PrivateDir(join(base, name))
}

// join is os.path.join(base, name): the paths it says are the Python tools' to the letter.
func join(base, name string) string {
	if base == "" || base[len(base)-1] == '/' {
		return base + name
	}
	return base + "/" + name
}

func ownedBy(st os.FileInfo, uid int) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(sys.Uid) == uid
}

// tempDir is Python's tempfile.gettempdir(): the first of $TMPDIR, $TEMP, $TMP, /tmp,
// /var/tmp, /usr/tmp and the working folder that this user can make a file in, made
// absolute; "" when there's none.
func tempDir() string {
	var dirs []string
	for _, env := range []string{"TMPDIR", "TEMP", "TMP"} {
		if d := os.Getenv(env); d != "" {
			dirs = append(dirs, d)
		}
	}
	dirs = append(dirs, "/tmp", "/var/tmp", "/usr/tmp")
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, wd)
	}
	for _, d := range dirs {
		if abs, err := filepath.Abs(d); err == nil {
			d = abs
		}
		f, err := os.CreateTemp(d, ".beam-probe-")
		if err != nil {
			continue
		}
		f.Close()
		os.Remove(f.Name())
		return d
	}
	return ""
}

// ErrBusy is a lock another process (or another open of the file) held for longer than
// Lock waited.
var ErrBusy = errors.New("the lock is held elsewhere")

// Lock takes an exclusive flock on path (made 0600 if it isn't there) and holds it until
// unlock is called. While another holds it, it asks again every 0.1 s until wait has
// passed, then fails with ErrBusy, as cectv's adapter_lock does: its lock and this one
// exclude each other.
func Lock(path string, wait time.Duration) (unlock func(), err error) {
	return LockContext(context.Background(), path, wait)
}

// LockContext is Lock, giving up with ctx's error as soon as ctx is done.
func LockContext(ctx context.Context, path string, wait time.Duration) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	end := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return func() { f.Close() }, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case !errors.Is(err, syscall.EWOULDBLOCK):
			f.Close()
			return nil, err
		}
		if !time.Now().Before(end) {
			f.Close()
			return nil, ErrBusy
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
