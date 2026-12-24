package netdial

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"time"
)

// errNoLimit is a connection that isn't TCP.
var errNoLimit = errors.New("can't limit how long this connection waits for an answer")

// AnsweredWithin has the system end c, a TCP connection or TLS over one, once something sent on it
// has gone unacknowledged for d. Without that it's sent again and again, for minutes, and arrives
// whenever the network is back: a key then does something long after it was pressed (#760). What was
// still on its way when the connection ended never arrives, and its reads and writes fail.
//
// It sees the network, and the other end's system, which acknowledges for a program that hangs.
// It ends the connection when it would send again, so up to twice as late as d. It counts for what's
// on its way already, and can be set anew before each write. 0 is the system's own limit.
func AnsweredWithin(c net.Conn, d time.Duration) error {
	return control(c, func(fd int) error { return answeredWithin(fd, d) })
}

type limitKey struct{}

// Limited is ctx for connections that only one press of a key needs: each Dialer connection made with it
// has AnsweredWithin's limit from the start.
func Limited(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, limitKey{}, d)
}

// Unanswered is how many bytes sent on c the other end hasn't acknowledged yet. (Once c is closed
// that's an error; when the system ended it, it's what it was then.)
func Unanswered(c net.Conn) (n int, err error) {
	err = control(c, func(fd int) (err error) {
		n, err = unanswered(fd)
		return err
	})
	return n, err
}

// control does f with c's TCP socket.
func control(c net.Conn, f func(fd int) error) error {
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	tcp, ok := c.(*net.TCPConn)
	if !ok {
		return errNoLimit
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return err
	}
	var ferr error
	if err := raw.Control(func(fd uintptr) { ferr = f(int(fd)) }); err != nil {
		return err
	}
	return ferr
}
