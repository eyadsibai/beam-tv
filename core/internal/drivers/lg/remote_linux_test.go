package lg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

// openPty is a new pseudo-terminal: the master, which the test types into, and the
// terminal the remote runs on.
func openPty(t *testing.T) (master, term *os.File) {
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
	term, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	return master, term
}

// lockedBuilder is a strings.Builder the remote and the test may share.
type lockedBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuilder) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// remoteTV is a TV, its SSAP connection a test server that hands out pointer's (wss://) address
// as the pointer socket.
func remoteTV(t *testing.T, pointer *wstest.Server) *TV {
	t.Helper()
	ssap := wstest.New(t, func(c *wstest.Conn, text string) {
		var req struct{ ID, URI string }
		json.Unmarshal([]byte(text), &req)
		if strings.HasSuffix(req.URI, "/getPointerInputSocket") {
			c.Text(fmt.Sprintf(`{"id":%q,"type":"response","payload":{"returnValue":true,"socketPath":%q}}`, req.ID, pointer.WSURL()))
		}
	})
	conn, err := ws.Dial(context.Background(), ssap.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Abort)
	tv := &TV{ws: conn, pending: map[string]chan message{}, events: make(chan message, 1024), done: make(chan struct{})}
	go tv.read()
	return tv
}

// rawSoon waits for the remote to put term in raw mode (so typing isn't echoed).
func rawSoon(t *testing.T, term *os.File) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if s, err := getTermios(term.Fd()); err == nil && s.Lflag&syscall.ECHO == 0 {
			return
		}
	}
	t.Fatal("the remote never put the terminal in raw mode")
}

// sameSettings compares two terminal settings, but for PENDIN, which a terminal may set
// on going back to canonical mode.
func sameSettings(a, b *syscall.Termios) bool {
	x, y := *a, *b
	x.Lflag &^= syscall.PENDIN
	y.Lflag &^= syscall.PENDIN
	return x == y
}

func TestRemoteCtrlCWhileTheTVStopsReading(t *testing.T) {
	pointer := wstest.NewTLS(t, nil) // a ws:// socketPath would be taken for wss://
	pointer.Deaf = true
	tv := remoteTV(t, pointer)
	master, term := openPty(t)
	before, err := getTermios(term.Fd())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ret := make(chan error, 1)
	go func() { ret <- runRemote(ctx, tv, term, &lockedBuilder{}) }()
	rawSoon(t, term)
	// Mute presses, until the sockets' buffers fill and a press blocks: the remote stops
	// reading the terminal, so the typing stalls too
	var typed atomic.Int64
	go func() {
		keys := []byte(strings.Repeat("m", 1024))
		for {
			n, err := master.Write(keys)
			typed.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()
	last, since := int64(-1), time.Now()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if n := typed.Load(); n != last {
			last, since = n, time.Now()
		} else if time.Since(since) > 500*time.Millisecond {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the presses never blocked")
		}
	}
	start := time.Now()
	cancel()
	select {
	case err := <-ret:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("runRemote: %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Ctrl-C didn't end a remote whose press is stuck (it waits for the write deadline)")
	}
	t.Logf("ended %v after the cancel", time.Since(start).Round(time.Millisecond))
	if after, err := getTermios(term.Fd()); err != nil || !sameSettings(before, after) {
		t.Errorf("terminal not restored: %+v, want %+v (%v)", after, before, err)
	}
}

func TestRemoteLeavesTheTVConnectedAfterQ(t *testing.T) {
	pointer := wstest.NewTLS(t, nil) // a ws:// socketPath would be taken for wss://
	tv := remoteTV(t, pointer)
	master, term := openPty(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ret := make(chan error, 1)
	go func() { ret <- runRemote(ctx, tv, term, &lockedBuilder{}) }()
	rawSoon(t, term)
	master.Write([]byte("q"))
	select {
	case err := <-ret:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("q didn't end the remote")
	}
	// a cancel after the remote has ended leaves the TV's connection alone
	cancel()
	select {
	case <-tv.done:
		t.Error("the TV's connection was aborted after a normal end")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestRemoteEndsWhenOnlyPointerCloses(t *testing.T) {
	pointer, opened := pointerPeer(t)
	tv := remoteTV(t, pointer)
	_, term := openPty(t)
	before, err := getTermios(term.Fd())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ret, done := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(done)
		ret <- runRemote(ctx, tv, term, &lockedBuilder{})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the terminal remote didn't end at cleanup")
		}
	})
	rawSoon(t, term)
	peer := pointerSession(t, opened)
	peer.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	select {
	case err := <-ret:
		if err == nil || err.Error() != "lost the connection to the TV" {
			t.Fatalf("pointer closed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the terminal remote stayed connected after the pointer socket closed")
	}
	if after, err := getTermios(term.Fd()); err != nil || !sameSettings(before, after) {
		t.Errorf("terminal not restored: %+v, want %+v (%v)", after, before, err)
	}
}

// The terminal remote says a lost connection the same way, and not as the limits' refusal.
func TestRemoteLostDuringAVolumeKeyIsntTheLimits(t *testing.T) {
	limitVolume(t, 25)
	for name, key := range map[string]string{"volume up": "+", "mute": "m"} {
		t.Run(name, func(t *testing.T) {
			pointer := wstest.NewTLS(t, nil)
			tv := remoteTV(t, pointer)
			tv.host = "127.0.0.1"
			master, term := openPty(t)
			var out lockedBuilder
			ret := make(chan error, 1)
			go func() { ret <- runRemote(t.Context(), tv, term, &out) }()
			rawSoon(t, term)
			master.WriteString(key + key)
			waitUntil(t, "the level asked for", func() bool {
				tv.mu.Lock()
				defer tv.mu.Unlock()
				return len(tv.pending) > 0
			})
			tv.ws.Abort()
			select {
			case err := <-ret:
				if err == nil || !strings.HasPrefix(err.Error(), "lost the connection to the TV") {
					t.Errorf("ended with %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the remote didn't end")
			}
			out.mu.Lock()
			defer out.mu.Unlock()
			if got := out.b.String(); strings.Contains(got, "volume limit") {
				t.Errorf("said %q", got)
			}
		})
	}
}
