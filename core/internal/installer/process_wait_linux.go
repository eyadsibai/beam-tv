package installer

import (
	"syscall"
	"unsafe"
)

// waitInstallerExit uses the same non-reaping waitid operation as os's
// Linux process wait code. The child's PID remains reserved until Cmd.Wait.
func waitInstallerExit(pid int) error {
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
