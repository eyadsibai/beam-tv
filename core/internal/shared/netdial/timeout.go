package netdial

import (
	"net"
	"time"
)

// WithIOTimeout gives each read and each write on c its own timeout, from its start, as a
// socket timeout has it: per operation, not for a whole request.
func WithIOTimeout(c net.Conn, timeout time.Duration) net.Conn { return ioTimeoutConn{c, timeout} }

type ioTimeoutConn struct {
	net.Conn
	timeout time.Duration
}

func (c ioTimeoutConn) Read(b []byte) (int, error) {
	c.Conn.SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.Read(b)
}

func (c ioTimeoutConn) Write(b []byte) (int, error) {
	c.Conn.SetWriteDeadline(time.Now().Add(c.timeout))
	return c.Conn.Write(b)
}
