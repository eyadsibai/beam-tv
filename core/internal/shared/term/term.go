//go:build linux || darwin

// Package term is the raw terminal the remotes run in (beam remote, for every driver that
// has one): a terminal's settings, raw mode as Python's tty.setraw makes it, and reads
// from it that can be ended.
package term

import (
	"io"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// MakeRaw is tty.setraw's change to a terminal's settings.
func MakeRaw(t *syscall.Termios) {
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

// Readable waits up to d for input on fd: whether there is some. A fd select can't
// watch is always readable (its reads block, as they did before).
func Readable(fd int, d time.Duration) (bool, error) {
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

// Interruptible is in made so that a read blocked on it can be ended. For a file (stdin)
// the reads wait for input with select, a tenth of a second at a time, and read only
// once there is some: release ends a read waiting so within that, and the file's own
// settings (blocking or not, shared with the shell and the terminal) are never changed.
// Any other reader comes back as it is, and a read blocked on it ends only when that
// read returns.
func Interruptible(in io.Reader) (r io.Reader, release func()) {
	f, ok := in.(*os.File)
	if !ok {
		return in, func() {}
	}
	p := &pollReader{fd: int(f.Fd()), stop: make(chan struct{})}
	return p, func() { p.once.Do(func() { close(p.stop) }) }
}

// pollReader reads fd once select says it has input, until stop closes.
type pollReader struct {
	fd   int
	stop chan struct{}
	once sync.Once
}

func (p *pollReader) Read(b []byte) (int, error) {
	for {
		select {
		case <-p.stop:
			return 0, os.ErrClosed
		default:
		}
		ready, err := Readable(p.fd, 100*time.Millisecond)
		if err == syscall.EINTR || err == nil && !ready {
			continue
		}
		if err != nil {
			return 0, err
		}
		n, err := syscall.Read(p.fd, b)
		switch {
		case err == syscall.EINTR || err == syscall.EAGAIN: // a non-blocking stdin as it came, say
			continue
		case err != nil:
			return 0, err
		case n == 0:
			return 0, io.EOF
		}
		return n, nil
	}
}

// Foreground says whether this process is in the foreground of its terminal, so that a
// Ctrl-C there reaches it and the programs it runs alike.
func Foreground() bool {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return false
	}
	defer tty.Close()
	var pgrp int32
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, tty.Fd(), syscall.TIOCGPGRP, uintptr(unsafe.Pointer(&pgrp)))
	return errno == 0 && int(pgrp) == syscall.Getpgrp()
}
