package demomode

import "syscall"

// listening says whether fd is a socket that takes connections. macOS has no answer to SO_ACCEPTCONN.
// It gives a TCP socket's state as the first byte of struct tcp_connection_info (netinet/tcp.h).
func listening(fd int) bool {
	const tcpConnectionInfo, tcpsListen = 0x106, 1
	v, err := syscall.GetsockoptInt(fd, syscall.IPPROTO_TCP, tcpConnectionInfo)
	return err == nil && v&0xff == tcpsListen
}
