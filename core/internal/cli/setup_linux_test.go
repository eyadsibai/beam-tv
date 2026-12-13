package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
	"unsafe"

	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
	"github.com/eyadsibai/beam-tv/core/internal/shared/term"
)

// typed makes stdin a terminal that passes on what's typed as it is, a \r too, and types text.
func typed(t *testing.T, text string) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo-terminals:", err)
	}
	t.Cleanup(func() { master.Close() })
	var unlock, n int32
	for req, arg := range map[uintptr]*int32{syscall.TIOCSPTLCK: &unlock, syscall.TIOCGPTN: &n} {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), req, uintptr(unsafe.Pointer(arg))); e != 0 {
			t.Fatal(e)
		}
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })
	raw, err := term.Get(tty.Fd())
	if err != nil {
		t.Fatal(err)
	}
	term.MakeRaw(raw)
	if err := term.Set(tty.Fd(), raw); err != nil {
		t.Fatal(err)
	}
	was := os.Stdin
	t.Cleanup(func() { os.Stdin = was })
	os.Stdin = tty
	if _, err := io.WriteString(master, text); err != nil {
		t.Fatal(err)
	}
}

// An answer may end in \r\n (one that expect types, say): the \r isn't part of it.
func TestAnswersThatEndInCRLF(t *testing.T) {
	setupBox(t, "")
	b := &beam{stdout: io.Discard, stderr: io.Discard}
	for _, c := range []struct {
		answer    string
		def, want bool
	}{{"\r\n", true, true}, {"\r\n", false, false}, {"n\r\n", true, false}, {"y\r\n", false, true}, {"\n", true, true}} {
		typed(t, c.answer)
		if got, err := b.yes(context.Background(), "well?", c.def); got != c.want || err != nil {
			t.Errorf("%q, by default %v: %v, %v", c.answer, c.def, got, err)
		}
	}
	tv := discover.Device{IP: "192.0.2.9", Kind: "dlna", Name: "Bravia"}
	for answer, want := range map[string]string{"\r\n": "dlna", "Den\r\n": "den"} {
		typed(t, answer)
		if got, err := b.askName(context.Background(), tv, nil); got != want || err != nil {
			t.Errorf("%q: %q, %v", answer, got, err)
		}
		typed(t, answer)
		if got, err := b.ask(context.Background(), "name?"); got+"\r\n" != answer || err != nil {
			t.Errorf("%q: %q, %v", answer, got, err)
		}
	}
}
