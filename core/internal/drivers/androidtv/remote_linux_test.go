package androidtv

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

func openPty(t *testing.T) (master, tty *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo-terminals here:", err)
	}
	var unlock, n int32
	syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock)))
	syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n)))
	tty, err = os.OpenFile("/dev/pts/"+strconv.Itoa(int(n)), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo-terminals here:", err)
	}
	t.Cleanup(func() { master.Close(); tty.Close() })
	return master, tty
}

// A typist is the remote running on a terminal.
type typist struct {
	t      *testing.T
	sim    *atvremote.Sim
	master *os.File
	out    text
	done   chan error
	cancel context.CancelFunc
	put    func() bool // the terminal is as it was
}

func remoteOn(t *testing.T) *typist {
	t.Helper()
	sim, d := aTV(t, nil)
	master, tty := openPty(t)
	before, _ := term.Get(tty.Fd())
	r := &typist{t: t, sim: sim, master: master, done: make(chan error, 1)}
	r.put = func() bool { now, _ := term.Get(tty.Fd()); return *now == *before }
	ctx, cancel := context.WithCancel(bg)
	r.cancel = cancel
	t.Cleanup(cancel)
	go func() { r.done <- d.Remote(ctx, tty, &r.out) }()
	eventually(t, "raw mode", func() bool { st, _ := term.Get(tty.Fd()); return st.Lflag&syscall.ICANON == 0 })
	return r
}

func (r *typist) ends() error {
	r.t.Helper()
	select {
	case err := <-r.done:
		if !r.put() {
			r.t.Error("the terminal wasn't put back")
		}
		if !strings.HasSuffix(r.out.String(), "\n") {
			r.t.Errorf("no line ended: %q", r.out.String())
		}
		return err
	case <-time.After(10 * time.Second):
		r.t.Fatal("the remote never ended")
		return nil
	}
}

func TestRemote(t *testing.T) {
	r := remoteOn(t)
	for i, k := range []string{"\x1b[A", "h", "+"} {
		r.master.WriteString(k)
		eventually(t, "the key", func() bool { return len(pressed(r.sim)) == i+1 })
	}
	r.master.WriteString("q")
	if err := r.ends(); err != nil {
		t.Error(err)
	}
	if k := pressed(r.sim); !reflect.DeepEqual(k, codes(t, "DPAD_UP", "HOME", "VOLUME_UP")) {
		t.Errorf("pressed %v", k)
	}
	if r.out.String() != remoteHelp+"\n\n" {
		t.Errorf("said %q", r.out.String())
	}
}

func TestRemoteEnds(t *testing.T) {
	r := remoteOn(t)
	r.cancel()
	if err := r.ends(); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	// the TV goes away while nobody presses anything
	r = remoteOn(t)
	r.sim.Close()
	says(t, r.ends(), device.ErrUnreachable, "the connection to the TV closed")
	// its window is closed
	r = remoteOn(t)
	r.master.Close()
	if err := <-r.done; err != nil {
		t.Errorf("hung up: %v", err)
	}
	// not a terminal: said before anything else; a TV that can't be reached: after the help
	p, w, _ := os.Pipe()
	defer p.Close()
	defer w.Close()
	var out text
	d := New(device.Config{Host: "127.250.250.250", Fields: map[string]string{"api_port": "1"}}).(*Driver)
	says(t, d.Remote(bg, p, &out), device.ErrCantDo, "remote needs a terminal")
	if out.String() != "" {
		t.Errorf("said %q", out.String())
	}
	_, tty := openPty(t)
	if err := d.Remote(bg, tty, &out); err == nil || out.String() != remoteHelp+"\n" {
		t.Errorf("no TV: %v, %q", err, out.String())
	}
}

func TestKeysFrom(t *testing.T) {
	sim, d := aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	run := func(reads ...string) (string, error) {
		var out strings.Builder
		keys := term.ReadKeys(readerFunc(func(b []byte) (int, error) {
			if len(reads) == 0 {
				return 0, io.EOF
			}
			n := copy(b, reads[0])
			reads = reads[1:]
			return n, nil
		}), time.Time{})
		defer keys.Stop()
		err := s.keysFrom(context.Background(), keys, pressesTo(&out), &out)
		return out.String(), err
	}
	keys := len(pressed(sim))
	const prompt = "\r\ntype (Enter sends, Esc cancels): "
	for _, c := range []struct {
		reads []string
		out   string
		typed []string
	}{
		{[]string{"t", "h", "ix", "\x7f", "\x1b[A", "\r"}, prompt + "hix\b \b\r\n", []string{"hi"}},
		{[]string{"t", "\x7f", "\x08", "é", "\n"}, prompt + "é\r\n", []string{"é"}},
		{[]string{"t", "h", "\x1b", "z"}, prompt + "h\r\n", nil},
		{[]string{"t", "\r"}, prompt + "\r\n", nil},
		{[]string{"t", "h", "\x03"}, prompt + "h", nil},
		{[]string{"t", "h", "\x04"}, prompt + "h", nil},
		{[]string{"t", "h"}, prompt + "h", nil},
		{[]string{"z", "\x03"}, "", nil}, {[]string{"\x04"}, "", nil}, {[]string{"q"}, "", nil},
		// what comes after a quit is no key
		{[]string{"\x03", "h"}, "", nil}, {[]string{"\x04", "h"}, "", nil}, {[]string{"q", "h"}, "", nil},
		{[]string{"t", "\x03", "h"}, prompt, nil}, {[]string{"t", "\x04", "h"}, prompt, nil},
	} {
		before := len(edits(sim))
		out, err := run(c.reads...)
		if err != nil || out != c.out {
			t.Errorf("%q: %q %v", c.reads, out, err)
		}
		if len(c.typed) > 0 {
			eventually(t, "the text", func() bool { return len(edits(sim)) > before })
		}
		if got := edits(sim)[before:]; !reflect.DeepEqual(got, c.typed) && len(got)+len(c.typed) > 0 {
			t.Errorf("%q: typed %v", c.reads, got)
		}
	}
	// nothing typed before Esc or a quit was sent: it would have come before this
	if _, err := run("t", "end", "\r"); err != nil {
		t.Error(err)
	}
	eventually(t, "the last text", func() bool { e := edits(sim); return len(e) > 0 && e[len(e)-1] == "end" })
	if got := edits(sim); !reflect.DeepEqual(got, []string{"hi", "é", "end"}) {
		t.Errorf("typed %v", got)
	}
	if got := pressed(sim); len(got) != keys {
		t.Errorf("pressed %v", got[keys:])
	}
	for _, c := range []struct {
		err  error
		want string
	}{{syscall.EIO, ""}, {io.EOF, ""}, {syscall.EBADF, "can't read the terminal: Bad file descriptor"}} {
		err := s.keysFrom(context.Background(), term.ReadKeys(readerFunc(func([]byte) (int, error) { return 0, c.err }), time.Time{}), pressesTo(io.Discard), io.Discard)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.HasPrefix(err.Error(), c.want[:24])) {
			t.Errorf("%v: %v", c.err, err)
		}
	}
	sim.Close()
	eventually(t, "a key that fails", func() bool { _, err := run("h"); return errors.Is(err, device.ErrUnreachable) })
	// Until the session knows, a line is still tried, and rightly said to be lost
	eventually(t, "the end", func() bool { return s.gone() != nil })
	_, err := run("t", "h", "\r")
	says(t, err, device.ErrUnreachable, "the connection to the TV closed")
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }
