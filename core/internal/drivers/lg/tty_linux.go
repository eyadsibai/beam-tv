package lg

import (
	"syscall"
	"unsafe"
)

const (
	ioctlGet = syscall.TCGETS
	ioctlSet = 0x5403 // TCSETSW: once what's written has gone out, as termios.TCSADRAIN
)

func getTermios(fd uintptr) (*syscall.Termios, error) {
	var t syscall.Termios
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlGet, uintptr(unsafe.Pointer(&t))); e != 0 {
		return nil, e
	}
	return &t, nil
}

func setTermios(fd uintptr, t *syscall.Termios) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlSet, uintptr(unsafe.Pointer(t))); e != 0 {
		return e
	}
	return nil
}

// selectRead is select(2) on the fds in r, for reading.
func selectRead(nfd int, r *syscall.FdSet, tv *syscall.Timeval) error {
	_, err := syscall.Select(nfd, r, nil, nil, tv)
	return err
}
