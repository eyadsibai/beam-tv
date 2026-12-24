package remotev2

import (
	"context"
	"net"
	"syscall"
	"testing"
	"time"
)

// Where nothing takes the connection, DialWait ends the wait, not the command's own time: the TV is looked for
// elsewhere then.
func TestDialWait(t *testing.T) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	syscall.Listen(fd, 0)
	sa, _ := syscall.Getsockname(fd)
	addr := (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: sa.(*syscall.SockaddrInet4).Port}).String()
	for range 3 { // the backlog is full then, and the next one gets no answer
		if c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
			t.Cleanup(func() { c.Close() })
		}
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if _, err := Ask(ctx, addr, 100*time.Millisecond); !Unreached(err) || ctx.Err() != nil {
		t.Errorf("%v; the command: %v", err, ctx.Err())
	}
}
