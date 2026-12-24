package lg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

// How the terminal remote's session goes, from its start to each of its ends.

// A remoteRun is the remote on a terminal of its own, on a simulated TV.
type remoteRun struct {
	t       *testing.T
	master  *os.File // typed into
	term    *os.File
	out     *lockedBuilder
	ssap    *wstest.Conn // the TV's ends
	pointer *wstest.Conn
	keys    *wstest.Server // what the pointer socket got
	cancel  context.CancelFunc
	ret     chan error
}

func startRemote(t *testing.T) *remoteRun {
	t.Helper()
	return startRemoteOn(t, func(b *lockedBuilder) io.Writer { return b })
}

// startRemoteOn is startRemote, writing to its out by way of screen.
func startRemoteOn(t *testing.T, screen func(*lockedBuilder) io.Writer) *remoteRun {
	t.Helper()
	pointer, opened := pointerPeer(t)
	watched := make(chan *wstest.Conn, 1)
	ssap := wstest.New(t, func(c *wstest.Conn, text string) {
		var req struct{ ID, URI, Type string }
		json.Unmarshal([]byte(text), &req)
		switch {
		case strings.HasSuffix(req.URI, "/getPointerInputSocket"):
			answer(c, req.ID, fmt.Sprintf(`{"returnValue":true,"socketPath":%q}`, pointer.WSURL()))
		case req.Type == "subscribe" && req.ID == "kbd":
			watched <- c
		}
	})
	conn, err := ws.Dial(context.Background(), ssap.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Abort)
	tv := &TV{host: "127.0.0.1", ws: conn, pending: map[string]chan message{}, events: make(chan message, 1024), done: make(chan struct{})}
	go tv.read()
	r := &remoteRun{t: t, out: &lockedBuilder{}, keys: pointer, ret: make(chan error, 1)}
	r.master, r.term = openPty(t)
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		r.ret <- runRemote(ctx, tv, r.term, screen(r.out))
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Error("the remote didn't end at cleanup")
		}
	})
	rawSoon(t, r.term)
	r.pointer = pointerSession(t, opened)
	select {
	case r.ssap = <-watched:
	case <-time.After(5 * time.Second):
		t.Fatal("the remote doesn't follow the TV's keyboard")
	}
	return r
}

func (r *remoteRun) said() string {
	r.out.mu.Lock()
	defer r.out.mu.Unlock()
	return r.out.b.String()
}

// shows waits until the remote has said all of want, and nothing else.
func (r *remoteRun) shows(want string) {
	r.t.Helper()
	waitUntil(r.t, fmt.Sprintf("the remote says %q, not %q", want, r.said()), func() bool { return len(r.said()) >= len(want) })
	time.Sleep(50 * time.Millisecond)
	if got := r.said(); got != want {
		r.t.Fatalf("the remote says %q, want %q", got, want)
	}
}

func (r *remoteRun) types(keys string) {
	r.t.Helper()
	if _, err := r.master.WriteString(keys); err != nil {
		r.t.Fatal(err)
	}
}

// keyboard is the TV's keyboard opening or closing.
func (r *remoteRun) keyboard(open bool) {
	answer(r.ssap, "kbd", fmt.Sprintf(`{"currentWidget":{"focus":%t}}`, open))
}

func (r *remoteRun) ends(how string) error {
	r.t.Helper()
	select {
	case err := <-r.ret:
		return err
	case <-time.After(5 * time.Second):
		r.t.Fatalf("the remote didn't end: %s", how)
		return nil
	}
}

const (
	lineKeys   = "\r\x1b[K🎮 remote keys"
	lineTyping = "\r\x1b[K⌨  typing on the TV  (Esc/Tab: remote keys)"
	lineMouse  = "\r\x1b[K🖱  mouse  (arrows move, Shift faster, Enter click, PgUp/PgDn scroll, Esc/c: remote keys)"
)

// All that a session says, as the TV's keyboard opens and closes meanwhile.
func TestRemoteSessionSays(t *testing.T) {
	r := startRemote(t)
	want := remoteHelp + "\n" + lineKeys
	r.shows(want)
	r.keyboard(true)
	want += lineTyping
	r.shows(want)
	r.types("\x1b") // on its own it's the Escape key, once nothing more came
	want += lineKeys
	r.shows(want)
	r.keyboard(true) // still open: the user's choice stays
	r.shows(want)
	r.types("c")
	want += lineMouse
	r.shows(want)
	r.keyboard(false) // the mouse's line stays
	r.shows(want)
	r.types("c")
	want += lineKeys
	r.shows(want)
	r.types("q")
	if err := r.ends("q"); err != nil {
		t.Error(err)
	}
	r.shows(want + "\n")
}

// What's typed after q is for the shell, and the pointer socket's reader has ended.
func TestRemoteLeavesTheTerminalToTheShell(t *testing.T) {
	watching := func() int {
		b := make([]byte, 1<<20)
		return strings.Count(string(b[:runtime.Stack(b, true)]), "DrainWithKeepalive(")
	}
	before := watching()
	r := startRemote(t)
	if watching() <= before {
		t.Fatal("no reader on the pointer socket")
	}
	r.types("q")
	if err := r.ends("q"); err != nil {
		t.Fatal(err)
	}
	r.types("ls\n")
	time.Sleep(200 * time.Millisecond) // for a reader that's still there to take it
	line := make(chan string, 1)
	go func() {
		b := make([]byte, 16)
		n, _ := r.term.Read(b)
		line <- string(b[:n])
	}()
	select {
	case got := <-line:
		if got != "ls\n" {
			t.Errorf("the shell reads %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Error("the shell reads nothing")
	}
	if n := watching(); n > before {
		t.Errorf("%d readers of the pointer socket still run", n-before)
	}
}

func TestRemoteEnds(t *testing.T) {
	t.Run("the terminal goes away", func(t *testing.T) {
		r := startRemote(t)
		r.master.Close()
		if err := r.ends("no terminal"); err != nil {
			t.Error(err)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		r := startRemote(t)
		r.cancel()
		if err := r.ends("stopped"); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	// the pointer socket's reason is the one said, though SSAP goes with it
	t.Run("the TV closes the pointer", func(t *testing.T) {
		r := startRemote(t)
		r.pointer.Frame(wstest.OpClose, true, []byte{0x03, 0xf3})
		if err := r.ends("the pointer closed"); err == nil || err.Error() != "lost the connection to the TV (pointer socket closed with code 1011)" {
			t.Error(err)
		}
	})
	t.Run("the TV closes the pointer during a key", func(t *testing.T) {
		limitVolume(t, 25)
		r := startRemote(t)
		r.types("+")
		time.Sleep(300 * time.Millisecond) // it waits for the level now
		r.pointer.Frame(wstest.OpClose, true, []byte{0x03, 0xf3})
		if err := r.ends("the pointer closed"); err == nil || err.Error() != "lost the connection to the TV (pointer socket closed with code 1011)" {
			t.Error(err)
		}
	})
	t.Run("a file isn't a terminal", func(t *testing.T) {
		f, err := os.Create(t.TempDir() + "/f")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := runRemote(context.Background(), &TV{}, f, &lockedBuilder{}); err != errNoTerminal {
			t.Error(err)
		}
	})
}

// An arrow whose bytes come apart is one key.
func TestRemoteReadsASplitKey(t *testing.T) {
	r := startRemote(t)
	r.types("\x1b[")
	time.Sleep(20 * time.Millisecond)
	r.types("A")
	if got := waitMessages(t, r.keys, 1); !slices.Equal(got, []string{"type:button\nname:UP\n\n"}) {
		t.Errorf("the TV got %q", got)
	}
}

// slowly is a terminal that takes its time over each write.
type slowly struct{ *lockedBuilder }

func (s slowly) Write(b []byte) (int, error) {
	time.Sleep(5 * time.Millisecond)
	return s.lockedBuilder.Write(b)
}

// Nothing more is shown once the terminal is the shell's again, however busy the TV's
// keyboard is.
func TestRemoteShowsNothingAfterItsEnd(t *testing.T) {
	for range 20 {
		r := startRemoteOn(t, func(b *lockedBuilder) io.Writer { return slowly{b} })
		for i := range 300 {
			r.keyboard(i%2 == 0)
		}
		r.types("\x03")
		time.Sleep(time.Millisecond)
		r.types("z") // read too, so that the end doesn't wait for the terminal
		if err := r.ends("Ctrl-C"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		if got := r.said(); !strings.HasSuffix(got, "\n") {
			t.Fatalf("after its last line the remote shows %q", got[strings.LastIndex(got, "\n"):])
		}
	}
}

// The remote ends as soon as the pointer goes: it doesn't wait for SSAP to follow.
func TestRemoteEndsWithThePointer(t *testing.T) {
	old := pointerSSAPGrace
	pointerSSAPGrace = time.Hour
	t.Cleanup(func() { pointerSSAPGrace = old })
	r := startRemote(t)
	r.pointer.Frame(wstest.OpClose, true, []byte{0x03, 0xf3})
	if err := r.ends("the pointer closed"); err == nil || err.Error() != "lost the connection to the TV (pointer socket closed with code 1011)" {
		t.Error(err)
	}
}
