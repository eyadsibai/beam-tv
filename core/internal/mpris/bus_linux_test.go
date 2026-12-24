package mpris

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dbus"
	"github.com/eyadsibai/rimokon/core/internal/shared/dbus/dbustest"
)

// onABus is a bridge with a connection to a bus of the test's own, and a caller's connection.
func onABus(t *testing.T) (*bridge, *dbus.Conn) {
	t.Helper()
	// No dbus-daemon skips the test, or fails it under RIMOKON_CONTRACT_STRICT=1
	bus := dbustest.Start(t, filepath.Join(t.TempDir(), "bus"), os.Getenv("RIMOKON_CONTRACT_STRICT") != "")
	dial := func() *dbus.Conn {
		c, err := dbus.Dial(bus.Address)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	b := newBridge(t)
	b.conn, b.last = dial(), map[string]string{}
	b.name = &ownedName{name: busName, backoff: newBackoff(30, 600), clock: time.Now, schedule: afterFunc,
		request: func() (bool, error) { return true, nil }, release: func() error { return nil }, log: func(string) {}}
	return b, dial()
}

// An answer the bus wouldn't take is an error, not no answer: a caller would wait 25 s.
func TestReply_OneTheBusWouldntTake(t *testing.T) {
	b, caller := onABus(t)
	b.conn.Handle(func(m *dbus.Message) {
		if m.Type == dbus.TypeCall {
			b.reply(m, "s", "a\x00b")
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := caller.Call(ctx, b.conn.Name(), objectPath, playerIface, "Ping", "")
	var e *dbus.Error
	if !errors.As(err, &e) || e.Name != "org.freedesktop.DBus.Error.Failed" {
		t.Errorf("%v", err)
	}
}

// What's said to have changed is what was sent: a change that couldn't be is sent with the next.
func TestUpdate_AChangeThatWasntSent(t *testing.T) {
	b, _ := onABus(t)
	b.o.Kind = "lg"
	b.cast = castState{"state": "playing", "title": "Movie", "src": "/v/a.mkv"}
	b.conn.Close()
	<-b.conn.Done()
	b.mu.Lock()
	b.update()
	b.mu.Unlock()
	if len(b.last) != 0 {
		t.Errorf("said, but not sent: %q", b.last)
	}
}

// seekeds counts the Seeked signals the caller is sent: the count, once it's want or more,
// or after a while.
func seekeds(t *testing.T, caller *dbus.Conn) func(want int) int {
	t.Helper()
	var n atomic.Int32
	caller.Handle(func(m *dbus.Message) {
		if m.Type == dbus.TypeSignal && m.Member == "Seeked" {
			n.Add(1)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := caller.AddMatch(ctx, "type='signal',member='Seeked'"); err != nil {
		t.Fatal(err)
	}
	return func(want int) int {
		for end := time.Now().Add(time.Second); time.Now().Before(end) && int(n.Load()) < max(want, 1); {
			time.Sleep(10 * time.Millisecond)
		}
		return int(n.Load())
	}
}

// castReport is the caster saying it's in state at position (seconds) of a 100 s video, the
// report before it made ago.
func castReport(b *bridge, state string, position int, ago time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.posAt = b.posAt.Add(-ago)
	b.cast = castState{"state": state, "title": "Movie", "src": "/v/a.mkv", "duration": 100.0, "position": float64(position)}
	b.update()
}

// A pause comes after the time played: it's no seek. A jump is.
func TestUpdate_PausedIsNoSeek(t *testing.T) {
	b, caller := onABus(t)
	b.o.Kind = "lg"
	got := seekeds(t, caller)
	castReport(b, "playing", 10, 0)
	castReport(b, "paused", 15, 5*time.Second) // played 5 s, then paused
	if n := got(0); n != 0 {
		t.Errorf("%d Seeked for a pause", n)
	}
	castReport(b, "paused", 60, 5*time.Second) // paused, it went on to 60 s: a seek
	if n := got(1); n != 1 {
		t.Errorf("%d Seeked for a jump, not 1", n)
	}
}

// caster is a caster's service the bridge follows (watchCast): each connection is handed to
// the test, once the bridge has asked to watch.
func caster(t *testing.T, b *bridge) <-chan net.Conn {
	t.Helper()
	dir, err := os.MkdirTemp("", "cast") // short: a socket's path has a limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	b.castSock = filepath.Join(dir, "control.sock")
	l, err := net.Listen("unix", b.castSock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	conns := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
			bufio.NewReader(c).ReadString('\n') // {"cmd": "watch"}
			conns <- c
		}
	}()
	b.wake = make(chan struct{}, 1)
	b.work.Add(1)
	go b.watchCast()
	t.Cleanup(func() { b.stop(); b.work.Wait() })
	return conns
}

// pokes counts the bridge's asks to see what the TV is doing, for a while.
func pokes(b *bridge, within time.Duration) int {
	n := 0
	for end := time.After(within); ; {
		select {
		case <-b.wake:
			n++
		case <-end:
			return n
		}
	}
}

// When the cast ends, the TV is asked what it went back to: once, whether the caster said
// so or just went.
func TestWatchCast_TheEndAsksTheTV(t *testing.T) {
	for name, last := range map[string]string{"said": `{"state": "idle"}` + "\n", "went": ""} {
		t.Run(name, func(t *testing.T) {
			b, _ := onABus(t)
			b.o.Kind = "lg"
			c := <-caster(t, b)
			io.WriteString(c, `{"state": "playing", "src": "/v/a.mkv", "duration": 100, "position": 1}`+"\n")
			if n := pokes(b, 300*time.Millisecond); n != 0 {
				t.Fatalf("%d asks while it plays", n)
			}
			io.WriteString(c, last)
			c.Close()
			if n := pokes(b, 500*time.Millisecond); n != 1 {
				t.Errorf("%d asks once it ended, not 1", n)
			}
		})
	}
}

// lockedBuilder is a strings.Builder that's written and read from more than one goroutine.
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

// The end doesn't wait for a name request the bus hasn't answered (up to 30 s, with the
// bridge's lock held), and says nothing of it, or of a release after it.
func TestName_TheEndWithARequestOut(t *testing.T) {
	dir, err := os.MkdirTemp("", "dbus") // short: a socket's path has a limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	bus := dbustest.Start(t, filepath.Join(dir, "bus"), os.Getenv("RIMOKON_CONTRACT_STRICT") != "")
	conn, err := dbus.Dial(bus.Address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	b := newBridge(t)
	var errs lockedBuilder
	b.o.Stderr, b.conn = &errs, conn
	b.name = b.ownName(conn)
	if err := bus.Freeze(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Thaw() })
	b.name.want(true)
	time.Sleep(200 * time.Millisecond) // the request is out
	closed := make(chan struct{})
	go func() { b.name.close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("the end waited for the bus to answer the request")
	}
	b.name.want(false)
	time.Sleep(200 * time.Millisecond)
	if e := errs.String(); e != "" {
		t.Errorf("it said %q", e)
	}
}
