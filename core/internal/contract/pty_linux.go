package contract

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// openPTY is a new pseudo-terminal: the terminal's side, and the program's.
func openPTY() (master, tty *os.File, err error) {
	if master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0); err != nil {
		return nil, nil, err
	}
	var unlock, n int32
	for _, c := range []struct {
		req uintptr
		arg *int32
	}{{syscall.TIOCSPTLCK, &unlock}, {syscall.TIOCGPTN, &n}} {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), c.req, uintptr(unsafe.Pointer(c.arg))); e != 0 {
			master.Close()
			return nil, nil, e
		}
	}
	if tty, err = os.OpenFile("/dev/pts/"+strconv.Itoa(int(n)), os.O_RDWR|syscall.O_NOCTTY, 0); err != nil {
		master.Close()
	}
	return master, tty, err
}

// drain waits until what's been written to a terminal has been sent (tcdrain).
func drain(tty *os.File) {
	syscall.Syscall(syscall.SYS_IOCTL, tty.Fd(), tcsbrk, 1)
}

const tcsbrk = 0x5409 // TCSBRK, which with 1 is tcdrain: not in package syscall
