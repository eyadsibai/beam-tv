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

// Open lock/state records without waiting for a FIFO reader or opening a
// final-component symlink. Check the opened descriptor, since a path's type
// can change between a separate stat and open.
func openRegular(path string, flags int, mode os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flags|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("state path is not a regular file")
	}
	return f, nil
}

// Intent records contain two or three words, and the sidecar one number.
// Do not read an unbounded regular file if state has been damaged.
func readWantRecord(f *os.File) ([]byte, error) {
	const maxStateRecord = 1024
	data, err := io.ReadAll(io.LimitReader(f, maxStateRecord+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxStateRecord {
		return nil, errors.New("mute request state is too large")
	}
	return data, nil
}

// LockState holds the lock file state/beam/<name> (which the Python tools take too) until
// the returned function is called. It waits its turn until ctx is done, then gives up
// with ctx's error.
func LockState(ctx context.Context, name string) (func(), error) {
	d := StateDir()
	if err := os.MkdirAll(d, 0o777); err != nil {
		return nil, err
	}
	f, err := openRegular(filepath.Join(d, name), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o666)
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
	f, err := openRegular(filepath.Join(d, name), flags, 0o666)
	if err != nil {
		return nil, nil, err
	}
	if err := flockWait(f, syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, nil, err
	}
	data, err := readWantRecord(f)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, data, nil
}

// The sequence sidecar is only a high-water mark, never an admitted intent.
// Replacing it atomically leaves an earlier accepted .want untouched even
// when a process dies while reserving its place.
func wantSequence(name string) int64 {
	path := filepath.Join(StateDir(), name+".seq")
	f, err := openRegular(path, os.O_RDONLY, 0)
	if err != nil {
		return 0
	}
	defer f.Close()
	data, err := readWantRecord(f)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || n < 0 || n == math.MaxInt64 {
		return 0
	}
	return n
}

func nextWant(name string, data []byte) (int64, error) {
	last, _ := wanted(data)
	latest := max(last, wantSequence(name))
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
	pruneSettled(name)
	return n
}

// WantReservation preserves request order without superseding an admitted
// action. If the sidecar cannot be written, the admitted sequence observed
// at reservation still lets us avoid overriding a later admitted action.
type WantReservation struct {
	sequence int64
	before   int64
	recorded bool
	busy     bool
}

// ReserveWant gives a request its place in order without admitting it.
// A discarded or interrupted reservation never supersedes an admitted one.
func ReserveWant(name string) WantReservation {
	f, data, err := lockWant(name, true)
	if err == nil {
		defer f.Close()
	} else {
		if errors.Is(err, ErrWantBusy) {
			return WantReservation{busy: true}
		}
		// The state may be read-only. Retain any readable admitted
		// sequence, even when we cannot record a reservation.
		data, err = readWant(name)
		if err != nil {
			return WantReservation{busy: errors.Is(err, ErrWantBusy)}
		}
	}
	last, _ := wanted(data)
	n, err := nextWant(name, data)
	if err != nil {
		return WantReservation{}
	}
	r := WantReservation{sequence: n, before: last}
	if f != nil {
		r.recorded = writeWantSequence(name, n) == nil
	}
	return r
}

func readWant(name string) ([]byte, error) {
	f, err := openRegular(filepath.Join(StateDir(), name), os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := flockWait(f, syscall.LOCK_SH); err != nil {
		return nil, err
	}
	return readWantRecord(f)
}

func writeWantSequence(name string, n int64) error {
	path := filepath.Join(StateDir(), name+".seq")
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = fmt.Fprintln(tmp, n)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// A damaged sequence may be a directory. Replace only an empty
	// directory at this exact state path; preserve any other contents.
	if st, err := os.Lstat(path); err == nil {
		if st.IsDir() {
			if err := os.Remove(path); err != nil {
				return err
			}
		} else if !st.Mode().IsRegular() && st.Mode()&os.ModeSymlink == 0 {
			// A FIFO, socket or other unrelated object is not a sequence.
			// Leave it alone and use the best-effort ordering path.
			return errors.New("mute request sequence is not a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return rename(tmp.Name(), path)
}

// AdmitWant promotes an authorized reservation unless a newer admitted
// request is still live or has already been sent. If the state is unwritable,
// use main's best-effort behavior: zero means no intent recorded. Callers
// must still check the volume policy before sending an unmute.
func AdmitWant(name, what string, r WantReservation, protectMute bool) (int64, bool, error) {
	if r.busy {
		return 0, false, ErrWantBusy
	}
	if r.sequence == 0 {
		return 0, true, nil
	}
	f, data, err := lockWant(name, false)
	if err == nil {
		defer f.Close()
	} else {
		if errors.Is(err, ErrWantBusy) {
			return 0, false, err
		}
		data, err = readWant(name)
		if errors.Is(err, ErrWantBusy) {
			return 0, false, err
		}
	}
	last, pid := wanted(data)
	// When a sidecar was lost or could not be written, a sequence can
	// have been reused. Do not override an admitted request that changed
	// since the reservation if the recorded ordering is uncertain.
	uncertain := !r.recorded || r.sequence > wantSequence(name)
	// An explicit mute is admitted immediately, never reserved. A changed
	// explicit mute after our reservation is therefore newer even if a
	// repaired sidecar has since caught up to the old sequence number.
	lastWhat := wantedAction(data)
	laterMute := last > r.before && lastWhat == "mute"
	if (last >= r.sequence || uncertain && last > r.before || laterMute) && countsAsAdmitted(name, last, pid, lastWhat, protectMute) {
		return 0, false, nil
	}
	if f == nil || writeWant(f, r.sequence, what) != nil {
		return 0, true, nil
	}
	pruneSettled(name)
	return r.sequence, true, nil
}

// AskedSince is whether a command asked after the one Want gave n, and is still there to
// do it: one killed while it waited doesn't count.
func AskedSince(name string, n int64) bool {
	newer, _ := CheckAskedSince(name, n, false)
	return newer
}

// CheckAskedSince distinguishes contention from an unavailable intent file.
// An unmute can decline to proceed when a newer request might be admitting.
func CheckAskedSince(name string, n int64, protectMute bool) (bool, error) {
	if n <= 0 {
		return false, nil
	}
	data, err := readWant(name)
	if err != nil {
		return false, err
	}
	last, pid := wanted(data)
	return last > n && countsAsAdmitted(name, last, pid, wantedAction(data), protectMute), nil
}

// A successful send can finish while a stopped process holds the old
// intent file. An empty marker for the exact sequence and owner PID is
// published atomically, without waiting on that lock. A subsequent admitted
// request removes the marker for the accepted intent it replaces.
func settledDir(name string) string { return filepath.Join(StateDir(), name+".sent") }

func settledPath(name string, n, pid int64) string {
	return filepath.Join(settledDir(name), fmt.Sprintf("%d.%d", n, pid))
}

func hasSettled(name string, n, pid int64) bool {
	if n <= 0 || pid <= 0 {
		return false
	}
	dir, err := os.Lstat(settledDir(name))
	if err != nil || !dir.IsDir() {
		return false
	}
	st, err := os.Lstat(settledPath(name, n, pid))
	return err == nil && st.Mode().IsRegular() && st.Size() == 0
}

func recordSettled(name string, n, pid int64) {
	dir := settledDir(name)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return
	}
	f, err := openRegular(settledPath(name, n, pid), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		f.Close()
	}
}

func forgetSettled(name string, n, pid int64) {
	if hasSettled(name, n, pid) {
		_ = os.Remove(settledPath(name, n, pid))
		_ = os.Remove(settledDir(name)) // only if empty
	}
}

// An older command may finish after another intent has already replaced
// it. Prune obsolete empty completion markers after admitting a new
// request, not just the marker of the immediately preceding intent.
// The per-output directory is exceptional state; touch at most 64
// entries and never delete a foreign path or nonregular marker.
func pruneSettled(name string) {
	dir := settledDir(name)
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	entries, _ := f.ReadDir(64)
	f.Close()
	for _, entry := range entries {
		a, b, ok := strings.Cut(entry.Name(), ".")
		if !ok {
			continue
		}
		n, nErr := strconv.ParseInt(a, 10, 64)
		pid, pidErr := strconv.ParseInt(b, 10, 64)
		if nErr != nil || pidErr != nil || n <= 0 || pid <= 0 || entry.Name() != fmt.Sprintf("%d.%d", n, pid) {
			continue
		}
		forgetSettled(name, n, pid)
	}
	_ = os.Remove(dir)
}

// A killed, never-completed request normally does not supersede another.
// For an older guarded unmute/toggle, an admitted explicit mute whose
// completion could not be recorded must be treated conservatively.
func countsAsAdmitted(name string, n, pid int64, what string, protectMute bool) bool {
	return pid == 0 || alive(pid) || hasSettled(name, n, pid) || protectMute && (what == "mute" || what == "toggle-mute" || what == "toggle")
}

// Settled marks request n, when it's still the last one asked, as sent: its pid goes (0),
// so the commands that asked before it skip theirs even after it has exited.
// If that update cannot be made, publish the completion marker for this process.
func Settled(name string, n int64) {
	if n <= 0 {
		return
	}
	owner := int64(os.Getpid())
	f, err := openRegular(filepath.Join(StateDir(), name), os.O_RDWR, 0)
	if err != nil {
		recordSettled(name, n, owner)
		return
	}
	defer f.Close()
	if flockWait(f, syscall.LOCK_EX) != nil {
		recordSettled(name, n, owner)
		return
	}
	data, err := readWantRecord(f)
	if err != nil {
		recordSettled(name, n, owner)
		return
	}
	fields := strings.Fields(string(data))
	if last, pid := wanted(data); last != n || pid != owner || len(fields) < 3 {
		return
	}
	err = f.Truncate(0)
	if err == nil {
		_, err = f.WriteAt([]byte(strconv.FormatInt(n, 10)+" 0 "+fields[2]+"\n"), 0)
	}
	if err != nil {
		recordSettled(name, n, owner)
		return
	}
	forgetSettled(name, n, owner)
}

func wantedAction(data []byte) string {
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return ""
	}
	return fields[len(fields)-1]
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

// ErrWantBusy indicates active contention, as distinct from state that cannot
// be written. A direct mute can proceed without ordering; a request that
// could unmute must not race a newer admitted action.
var ErrWantBusy = errors.New("mute ordering lock is busy")

func flockWait(f *os.File, how int) error {
	deadline := time.Now().Add(250 * time.Millisecond)
	for {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if err != syscall.EINTR && err != syscall.EWOULDBLOCK {
			return err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return ErrWantBusy
		}
		time.Sleep(min(left, 10*time.Millisecond))
	}
}
