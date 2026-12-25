package demomode

import "syscall"

// listening says whether fd is a socket that takes connections.
func listening(fd int) bool {
	v, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_ACCEPTCONN)
	return err == nil && v == 1
}
