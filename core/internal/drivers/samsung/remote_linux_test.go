package samsung

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// openPty is a new pseudo-terminal: the master, which the test types into, and the
// terminal the remote runs on.
func openPty(t *testing.T) (master, tty *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo-terminals:", err)
	}
	t.Cleanup(func() { master.Close() })
	var unlock int32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); e != 0 {
		t.Fatal(e)
	}
	var n uint32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); e != 0 {
		t.Fatal(e)
	}
	tty, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })
	return master, tty
}

type lockedBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuilder) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuilder) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// waitKeys waits for the TV to have n keys.
func waitKeys(t *testing.T, tv *fakeTV, n int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if keys, _, _, _, _ := tv.state(); len(keys) >= n {
			return
		}
	}
	t.Fatalf("the TV never got %d keys", n)
}

// The remote: its help, keys from the terminal in raw mode until q, and the terminal
// put back as it was, with a line ended.
func TestRemote(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	master, tty := openPty(t)
	before, _ := term.Get(tty.Fd())
	s := connect(t, tv.driver())
	var out lockedBuilder
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // a test that fails ends the remote too
	go func() { done <- s.Remote(ctx, tty, &out) }()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if st, _ := term.Get(tty.Fd()); st.Lflag&syscall.ICANON == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("never raw")
		}
	}
	for i, k := range []string{"\x1b[A", "h", "+"} { // (keys it ignores: TestKeysFromReads)
		master.Write([]byte(k))
		waitKeys(t, tv, i+1)
	}
	master.Write([]byte("q"))
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("q didn't quit")
	}
	if keys, _, _, _, _ := tv.state(); strings.Join(keys, " ") != "KEY_UP KEY_HOME KEY_VOLUP" {
		t.Errorf("keys %v", keys)
	}
	if out.String() != remoteHelp+"\n\n" {
		t.Errorf("said %q", out.String())
	}
	if after, _ := term.Get(tty.Fd()); *after != *before {
		t.Error("the terminal wasn't put back")
	}
}

// Not a terminal: said so, nothing shown; a key the TV doesn't take ends it, in the key's
// words; ctx's end ends it too.
func TestRemoteEnds(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	r, w, _ := os.Pipe()
	defer r.Close()
	defer w.Close()
	var out lockedBuilder
	if err := connect(t, tv.driver()).Remote(context.Background(), r, &out); err == nil ||
		err.Error() != "remote needs a terminal" || out.String() != "" {
		t.Errorf("a pipe: %v, %q", err, out.String())
	}
	d := tv.driver()
	d.tlsPort = "1"
	master, tty := openPty(t)
	before, _ := term.Get(tty.Fd())
	master.Write([]byte("h"))
	hctx, hcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer hcancel()
	err := connect(t, d).Remote(hctx, tty, &out)
	if err == nil || !strings.HasPrefix(err.Error(), "TV at 127.0.0.1 didn't take the key press (") {
		t.Errorf("TV off: %v", err)
	}
	if after, _ := term.Get(tty.Fd()); *after != *before {
		t.Error("TV off: the terminal wasn't put back")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- connect(t, tv.driver()).Remote(ctx, tty, &out) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Errorf("cancelled: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ctx's end didn't end it")
	}
	if after, _ := term.Get(tty.Fd()); *after != *before {
		t.Error("cancelled: the terminal wasn't put back")
	}
	_ = device.ErrCantDo
}

// A terminal that goes away (its other end closed) is the end of input: the remote ends
// (samsungtv read nothing on and on there).
func TestRemoteTerminalGone(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	master, tty := openPty(t)
	done := make(chan error, 1)
	var out lockedBuilder
	go func() { done <- connect(t, tv.driver()).Remote(context.Background(), tty, &out) }()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if st, _ := term.Get(tty.Fd()); st.Lflag&syscall.ICANON == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("never raw")
		}
	}
	master.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("gone: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a terminal that went away didn't end it")
	}
}

// A read that says EIO with the terminal still there (an orphaned process group's, or the
// moment before a closed window is gone) ends the remote as q does: nothing said, the
// terminal put back and a line ended, and the TV's connection closed with the session.
func TestRemoteReadGivesEIO(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	_, tty := openPty(t)
	before, _ := term.Get(tty.Fd())
	old := readKeys
	t.Cleanup(func() { readKeys = old })
	readKeys = func(io.Reader, time.Time) *term.Keys {
		if st, _ := term.Get(tty.Fd()); st.Lflag&syscall.ICANON != 0 {
			t.Error("not raw when it reads")
		}
		return term.ReadKeys(io.MultiReader(strings.NewReader("h"), failingReader{syscall.EIO}), time.Time{})
	}
	s := connect(t, tv.driver())
	var out lockedBuilder
	if err := s.Remote(context.Background(), tty, &out); err != nil {
		t.Errorf("got %v, want the end", err)
	}
	waitKeys(t, tv, 1) // so there was a connection to close
	if out.String() != remoteHelp+"\n\n" {
		t.Errorf("said %q", out.String())
	}
	if after, _ := term.Get(tty.Fd()); *after != *before {
		t.Error("the terminal wasn't put back")
	}
	s.Close()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		tv.mu.Lock()
		opens, closes := tv.opens, tv.closes
		tv.mu.Unlock()
		if opens == 2 && closes == 2 { // the pairing connection and the one that sent the key
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%d connections, %d closed", opens, closes)
		}
	}
}
