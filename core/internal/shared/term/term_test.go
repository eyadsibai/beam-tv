//go:build linux || darwin

package term

import (
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
)

// MakeRaw is tty.setraw: no echo, no line editing, no signals from keys, 8 bits, one
// byte a read.
func TestMakeRaw(t *testing.T) {
	var s syscall.Termios
	s.Lflag = syscall.ECHO | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	s.Iflag = syscall.ICRNL | syscall.IXON
	s.Oflag = syscall.OPOST
	MakeRaw(&s)
	if s.Lflag&(syscall.ECHO|syscall.ICANON|syscall.ISIG|syscall.IEXTEN) != 0 || s.Iflag&(syscall.ICRNL|syscall.IXON) != 0 ||
		s.Oflag&syscall.OPOST != 0 || s.Cflag&syscall.CS8 != syscall.CS8 || s.Cc[syscall.VMIN] != 1 || s.Cc[syscall.VTIME] != 0 {
		t.Errorf("not raw: %+v", s)
	}
}

// A pipe isn't a terminal.
func TestGetOnAPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := Get(r.Fd()); err == nil {
		t.Error("Get on a pipe: no error")
	}
}

// A read from Interruptible's reader returns what's written, and ends at once on release.
func TestInterruptible(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	in, release := Interruptible(r)
	w.Write([]byte("k"))
	b := make([]byte, 4)
	if n, err := in.Read(b); n != 1 || err != nil || b[0] != 'k' {
		t.Errorf("read %q %v", b[:n], err)
	}
	if ready, err := Readable(int(r.Fd()), 10*time.Millisecond); ready || err != nil {
		t.Errorf("nothing written, yet readable: %v %v", ready, err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := in.Read(b)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	release()
	release() // twice is fine
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrClosed) {
			t.Errorf("released read: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("release didn't end the read")
	}
	w.Close()
	in2, _ := Interruptible(r)
	if _, err := in2.Read(b); err != io.EOF {
		t.Errorf("at the end: %v, want EOF", err)
	}
	// any other reader comes back as it is
	if got, _ := Interruptible(io.MultiReader()); got == nil {
		t.Error("nil reader")
	}
}
