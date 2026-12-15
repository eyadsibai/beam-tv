package mpris

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/dbus"
	"github.com/eyadsibai/beam-tv/core/internal/shared/dbus/dbustest"
)

// onABus is a bridge with a connection to a bus of the test's own, and a caller's connection.
func onABus(t *testing.T) (*bridge, *dbus.Conn) {
	t.Helper()
	// No dbus-daemon skips the test, or fails it under BEAM_CONTRACT_STRICT=1
	bus := dbustest.Start(t, filepath.Join(t.TempDir(), "bus"), os.Getenv("BEAM_CONTRACT_STRICT") != "")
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
