package contract

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"
)

// openPTY is a new pseudo-terminal: the terminal's side, and the program's.
func openPTY() (master, tty *os.File, err error) {
	if master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0); err != nil {
		return nil, nil, err
	}
	var name [128]byte
	for _, c := range []struct {
		req uintptr
		arg unsafe.Pointer
	}{{syscall.TIOCPTYGRANT, nil}, {syscall.TIOCPTYUNLK, nil}, {syscall.TIOCPTYGNAME, unsafe.Pointer(&name[0])}} {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), c.req, uintptr(c.arg)); e != 0 {
			master.Close()
			return nil, nil, e
		}
	}
	path, _, _ := bytes.Cut(name[:], []byte{0})
	if tty, err = os.OpenFile(string(path), os.O_RDWR|syscall.O_NOCTTY, 0); err != nil {
		master.Close()
	}
	return master, tty, err
}

// drain waits until what's been written to a terminal has been sent (tcdrain).
func drain(tty *os.File) {
	syscall.Syscall(syscall.SYS_IOCTL, tty.Fd(), syscall.TIOCDRAIN, 0)
}
