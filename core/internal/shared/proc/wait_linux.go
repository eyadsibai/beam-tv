package proc

import (
	"syscall"
	"unsafe"
)

// WaitExit waits until the child pid has exited, without reaping it: its PID stays
// reserved until the caller's Cmd.Wait, so a signal sent to its number or its group
// can't reach a process that took the number over. It uses the same non-reaping waitid
// operation as os's Linux process wait code. what is for macOS's one error of its own.
func WaitExit(pid int, what string) error {
	const pPID = 1      // waitid's P_PID
	var info [16]uint64 // opaque, aligned 128-byte Linux siginfo_t
	for {
		_, _, err := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid), uintptr(unsafe.Pointer(&info[0])),
			uintptr(syscall.WEXITED|syscall.WNOWAIT), 0, 0)
		if err == syscall.EINTR {
			continue
		}
		if err != 0 {
			return err
		}
		return nil
	}
}
