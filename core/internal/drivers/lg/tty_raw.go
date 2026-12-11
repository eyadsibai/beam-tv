//go:build linux || darwin

package lg

import (
	"syscall"
	"time"
	"unsafe"
)

// makeRaw is tty.setraw's change to a terminal's settings.
func makeRaw(t *syscall.Termios) {
	t.Iflag &^= syscall.BRKINT | syscall.ICRNL | syscall.INPCK | syscall.ISTRIP | syscall.IXON
	t.Oflag &^= syscall.OPOST
	t.Cflag &^= syscall.CSIZE | syscall.PARENB
	t.Cflag |= syscall.CS8
	t.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.IEXTEN | syscall.ISIG
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
}

// fdBit is where fd's bit is in an FdSet: the word, and the bit in it. ok is false for
// an fd past the set's end.
func fdBit(s *syscall.FdSet, fd int) (word int, bit uint, ok bool) {
	w := int(unsafe.Sizeof(s.Bits[0])) * 8
	if fd < 0 || fd >= len(s.Bits)*w {
		return 0, 0, false
	}
	return fd / w, uint(fd % w), true
}

// readable waits up to d for input on fd: whether there is some. A fd select can't
// watch is always readable (its reads block, as they did before).
func readable(fd int, d time.Duration) (bool, error) {
	var r syscall.FdSet
	word, bit, ok := fdBit(&r, fd)
	if !ok {
		return true, nil
	}
	r.Bits[word] |= 1 << bit
	tv := syscall.NsecToTimeval(d.Nanoseconds())
	if err := selectRead(fd+1, &r, &tv); err != nil {
		return false, err
	}
	return r.Bits[word]&(1<<bit) != 0, nil
}
