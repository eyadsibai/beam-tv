package simkit

import (
	"errors"
	"syscall"
)

// Deafen has the system drop all that comes for c, a TCP connection, as a network that's gone does:
// no acknowledgement goes back either. A deaf listener's callers keep dialing.
// (testguard.OwnNetwork is where that's allowed.)
func Deafen(c any) error {
	return onSocket(c, func(fd int) error {
		return syscall.AttachLsf(fd, []syscall.SockFilter{{Code: syscall.BPF_RET | syscall.BPF_K}})
	})
}

// Hear is the network's return: what's sent again now arrives.
func Hear(c any) error { return onSocket(c, syscall.DetachLsf) }

func onSocket(c any, f func(fd int) error) error {
	s, ok := c.(syscall.Conn)
	if !ok {
		return errors.New("not a socket")
	}
	raw, err := s.SyscallConn()
	if err != nil {
		return err
	}
	var ferr error
	if err := raw.Control(func(fd uintptr) { ferr = f(int(fd)) }); err != nil {
		return err
	}
	return ferr
}

// Deafen deafens every connection there is, and Hear ends that.
func (g *Gate) Deafen() error { return g.each(Deafen) }
func (g *Gate) Hear() error   { return g.each(Hear) }

func (g *Gate) each(f func(any) error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	var errs []error
	for c := range g.conns {
		errs = append(errs, f(c.Conn))
	}
	return errors.Join(errs...)
}
