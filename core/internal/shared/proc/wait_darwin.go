package proc

import (
	"fmt"
	"syscall"
)

// WaitExit waits until the child pid has exited, without reaping it: its PID stays
// reserved until the caller's Cmd.Wait. what names the child in the one error WaitExit
// makes itself. Darwin's waitid can report a stopped child as exited. A kqueue NOTE_EXIT
// observes the actual exit without reaping the child or releasing its PID.
func WaitExit(pid int, what string) error {
	syscall.ForkLock.RLock()
	fd, err := syscall.Kqueue()
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	change := []syscall.Kevent_t{{Ident: uint64(pid), Filter: syscall.EVFILT_PROC,
		Flags: syscall.EV_ADD | syscall.EV_ONESHOT, Fflags: syscall.NOTE_EXIT}}
	for {
		_, err = syscall.Kevent(fd, change, nil, &syscall.Timespec{})
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.ESRCH {
			// The child exited before registration. No one has called Wait.
			return nil
		}
		if err != nil {
			return err
		}
		break
	}
	var event [1]syscall.Kevent_t
	for {
		n, err := syscall.Kevent(fd, nil, event[:], nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		e := event[0]
		if e.Flags&syscall.EV_ERROR != 0 {
			return syscall.Errno(e.Data)
		}
		if e.Ident != uint64(pid) || e.Filter != syscall.EVFILT_PROC || e.Fflags&syscall.NOTE_EXIT == 0 {
			return fmt.Errorf("unexpected %s exit event", what)
		}
		return nil
	}
}
