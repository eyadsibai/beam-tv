package samsung

import (
	"context"
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// A device that misses the first connection to 8002 and takes a later one doesn't get the token either
// (#901): who's there is checked on the connection that would carry it. (Linux, where a full listen queue
// drops a connection, which is then tried again after a second.)
func TestTheTokenIsntShownToWhatAnswersLate(t *testing.T) {
	fresh(t, savedAt("127.0.0.1", tvMAC))
	lan(t, "", map[string]string{"127.0.0.1": otherMAC})
	tv := newFakeTV(t)
	token(t, "12345678")
	tv.tokens["12345678"] = true
	d := tv.at("127.0.0.1", tvMAC)
	d.infoPort = "1"
	behind := net.JoinHostPort("127.0.0.1", d.tlsPort)
	d.tlsPort = takesLate(t, behind, 300*time.Millisecond)
	if err := connect(t, d).Key(context.Background(), "home"); !errors.Is(err, device.ErrNoAnswer) {
		t.Errorf("%v", err)
	}
	if len(tv.shown) != 0 {
		t.Errorf("%d tokens shown", len(tv.shown))
	}
}

// takesLate is a port that drops connections for a while, and then passes them on to behind.
func takesLate(t *testing.T, behind string, after time.Duration) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	raw, err := l.(*net.TCPListener).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var short error
	if err := raw.Control(func(fd uintptr) { short = syscall.Listen(int(fd), 0) }); err != nil || short != nil {
		t.Fatal(err, short)
	}
	for full := false; !full; { // the queue
		c, err := net.DialTimeout("tcp4", l.Addr().String(), 100*time.Millisecond)
		if full = err != nil; !full {
			t.Cleanup(func() { c.Close() })
		}
	}
	time.AfterFunc(after, func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				to, err := net.Dial("tcp4", behind)
				if err != nil {
					return
				}
				defer to.Close()
				go io.Copy(to, c)
				io.Copy(c, to)
			}()
		}
	})
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}
