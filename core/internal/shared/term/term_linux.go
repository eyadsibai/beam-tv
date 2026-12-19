package term

import (
	"syscall"
	"unsafe"
)

const (
	ioctlGet = syscall.TCGETS
	ioctlSet = syscall.TCSETS // at once, as termios.TCSANOW (see Set)
)

// Get is the terminal fd's settings; an error when fd isn't a terminal.
func Get(fd uintptr) (*syscall.Termios, error) {
	var t syscall.Termios
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlGet, uintptr(unsafe.Pointer(&t))); e != 0 {
		return nil, e
	}
	return &t, nil
}

// Set changes the terminal fd's settings at once. It never waits for what's been written to
// go out (termios.TCSADRAIN): on macOS that wait lasts until the terminal's other side has
// read it all, so a remote in a terminal nobody reads could neither start nor end. Nothing
// is lost by it: what's written is made ready for the terminal (OPOST) as it's written.
func Set(fd uintptr, t *syscall.Termios) error {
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
