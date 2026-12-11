//go:build linux || darwin

package lg

import (
	"io"
	"os"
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

// interruptible is in made so that a read blocked on it can be ended. For a file (stdin)
// it's a non-blocking copy of its descriptor, which release closes: that wakes a read
// waiting on it, and release then puts the file back in blocking mode. Any other reader
// comes back as it is, and a read blocked on it ends only when that read returns.
func interruptible(in io.Reader) (r io.Reader, release func()) {
	f, ok := in.(*os.File)
	if !ok {
		return in, func() {}
	}
	orig := int(f.Fd())
	fd, err := syscall.Dup(orig)
	if err != nil {
		return in, func() {}
	}
	if err := syscall.SetNonblock(fd, true); err != nil {
		syscall.Close(fd)
		return in, func() {}
	}
	d := os.NewFile(uintptr(fd), f.Name()) // pollable, as it's non-blocking
	return d, func() {
		d.Close()
		syscall.SetNonblock(orig, false) // the flag is the open file's, shared with the copy
	}
}
