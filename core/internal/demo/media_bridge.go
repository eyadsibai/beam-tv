//go:build linux || darwin

package demo

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

const (
	registerMedia = byte('R')
	clearMedia    = byte('C')
	acceptedMedia = byte('A')
	refusedMedia  = byte('X')
)

// mediaBridge runs in the supervisor. It retains a duplicate of the caster's
// actual listener so even an unexpectedly closed child descriptor cannot let
// a different process acquire an authorized port while the session owns it.
type mediaBridge struct {
	conn   *net.UnixConn
	policy *demomode.Policy
}

func newMediaBridge(policy *demomode.Policy) (*mediaBridge, *os.File, error) {
	conn, fd, err := inheritedSocketPair()
	if err != nil {
		return nil, nil, err
	}
	return &mediaBridge{conn: conn, policy: policy}, fd, nil
}

func (b *mediaBridge) Close() error { return b.conn.Close() }

func (b *mediaBridge) Serve(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { b.Close() })
	defer stop()
	defer b.Close()
	var owned *net.TCPListener
	clear := func() {
		if owned != nil {
			b.policy.ClearMedia(owned)
			owned.Close()
			owned = nil
		}
	}
	defer clear()
	message := make([]byte, 1)
	control := make([]byte, syscall.CmsgSpace(4*4))
	for {
		n, size, flags, _, err := b.conn.ReadMsgUnix(message, control)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if n == 0 && size == 0 {
			return nil
		}
		fds, rightsErr := mediaRights(control[:size])
		accepted := false
		if rightsErr == nil && n == 1 && flags&syscall.MSG_CTRUNC == 0 {
			switch message[0] {
			case registerMedia:
				if len(fds) == 1 && owned == nil {
					l, err := mediaListener(fds[0])
					fds = nil // converted or closed by mediaListener
					if err == nil {
						if err = b.policy.RegisterMedia(l); err == nil {
							owned = l
							accepted = true
						} else {
							l.Close()
						}
					}
				}
			case clearMedia:
				if len(fds) == 0 {
					clear()
					accepted = true
				}
			}
		}
		for _, fd := range fds {
			syscall.Close(fd)
		}
		answer := refusedMedia
		if accepted {
			answer = acceptedMedia
		}
		if _, err := b.conn.Write([]byte{answer}); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}

func mediaRights(data []byte) ([]int, error) {
	messages, err := syscall.ParseSocketControlMessage(data)
	if err != nil {
		return nil, err
	}
	var fds []int
	var invalid error
	for _, msg := range messages {
		rights, err := syscall.ParseUnixRights(&msg)
		if err != nil {
			invalid = err
			continue
		}
		for _, fd := range rights {
			syscall.CloseOnExec(fd)
		}
		fds = append(fds, rights...)
	}
	return fds, invalid
}

func mediaListener(fd int) (*net.TCPListener, error) {
	// FileListener duplicates the inherited descriptor. Always close the
	// original received descriptor, including on failure.
	file := os.NewFile(uintptr(fd), "demo media listener")
	defer file.Close()
	l, err := net.FileListener(file)
	if err != nil {
		return nil, err
	}
	tcp, ok := l.(*net.TCPListener)
	if !ok {
		l.Close()
		return nil, errors.New("demo media is not a TCP listener")
	}
	return tcp, nil
}

// mediaRegistrar runs in the caster child. It sends actual listener ownership
// over its private inherited channel and waits for the supervisor's approval.
type mediaRegistrar struct {
	conn *net.UnixConn
	mu   sync.Mutex
}

func newMediaRegistrar(fd *os.File) (*mediaRegistrar, error) {
	if fd == nil {
		return nil, errors.New("missing demo media channel")
	}
	conn, err := net.FileConn(fd)
	fd.Close()
	if err != nil {
		return nil, err
	}
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		return nil, errors.New("demo media channel is not a Unix socket")
	}
	return &mediaRegistrar{conn: unix}, nil
}
func (r *mediaRegistrar) Close() error { return r.conn.Close() }

func (r *mediaRegistrar) Register(l *net.TCPListener) error {
	fd, err := l.File()
	if err != nil {
		return err
	}
	defer fd.Close()
	return r.request(registerMedia, syscall.UnixRights(int(fd.Fd())))
}
func (r *mediaRegistrar) Clear() error { return r.request(clearMedia, nil) }

func (r *mediaRegistrar) request(op byte, rights []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	fail := func(err error) error { r.Close(); return err }
	if err := r.conn.SetDeadline(time.Now().Add(childHandshakeTime)); err != nil {
		return fail(err)
	}
	if n, control, err := r.conn.WriteMsgUnix([]byte{op}, rights, nil); err != nil || n != 1 || control != len(rights) {
		if err == nil {
			err = io.ErrShortWrite
		}
		return fail(err)
	}
	var ack [1]byte
	if _, err := io.ReadFull(r.conn, ack[:]); err != nil {
		return fail(err)
	}
	if err := r.conn.SetDeadline(time.Time{}); err != nil {
		return fail(err)
	}
	if ack[0] != acceptedMedia {
		return errors.New("demo supervisor refused the media listener")
	}
	return nil
}
