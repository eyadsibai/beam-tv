//go:build darwin

package caster

import (
	"net"
	"syscall"
)

// peerPID is the process that listens at the other end of a Unix socket, as the kernel has it;
// 0 when it can't say.
func peerPID(c *net.UnixConn) int {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0
	}
	pid := 0
	raw.Control(func(fd uintptr) {
		if n, err := syscall.GetsockoptInt(int(fd), 0, 2); err == nil { // SOL_LOCAL, LOCAL_PEERPID
			pid = n
		}
	})
	return pid
}
