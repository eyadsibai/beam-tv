package netdial

import (
	"syscall"
	"time"
)

// tcpRxtConnDropTime is TCP_RXT_CONNDROPTIME (netinet/tcp.h; not in tcp(4), nor in package syscall),
// in whole seconds. They count from the first time something is sent again (tcp_timer.c).
const tcpRxtConnDropTime = 0x80

func answeredWithin(fd int, d time.Duration) error {
	secs := (d + time.Second - 1) / time.Second // up: 0 would be no limit
	return syscall.SetsockoptInt(fd, syscall.IPPROTO_TCP, tcpRxtConnDropTime, int(secs))
}

// soNWrite is SO_NWRITE (sys/socket.h; not in package syscall): the bytes in the send buffer, where
// they stay until they're acknowledged.
const soNWrite = 0x1024

func unanswered(fd int) (int, error) {
	return syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, soNWrite)
}
