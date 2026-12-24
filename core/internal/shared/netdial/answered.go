package netdial

import (
	"crypto/tls"
	"errors"
	"net"
	"syscall"
	"time"
)

// errNoLimit is a connection AnsweredWithin can't limit: not TCP, or a system without the option.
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
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	s, ok := c.(syscall.Conn)
	if !ok {
		return errNoLimit
	}
	if _, ok := c.(*net.TCPConn); !ok {
		return errNoLimit
	}
	raw, err := s.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	if err := raw.Control(func(fd uintptr) { serr = answeredWithin(int(fd), d) }); err != nil {
		return err
	}
	return serr
}
