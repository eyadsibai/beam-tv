//go:build linux || darwin

package demo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

const childHandshakeTime = 5 * time.Second
const maxChildFrame = 16 << 10

// The inherited Unix socket is the capability. Neither a user-supplied
// environment variable nor a TV name can activate a child session.
type childManifest struct {
	ID            string
	Root          string
	Device, Inode uint64
	Endpoints     demomode.Endpoints
	CasterPID     int
	Request       childRequest
}

type childLink struct {
	conn     *net.UnixConn
	manifest childManifest
}

func identity(info os.FileInfo) (device, inode uint64, owned bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return uint64(stat.Dev), uint64(stat.Ino), stat.Uid == uint32(os.Getuid())
}

// childLink creates a private, inherited channel. After starting a child with
// fd in ExtraFiles[0], the supervisor closes its copy of fd and authenticates
// the child before it is used. Keep the other end open for the child's lifetime.
func (s *Session) childLink() (*childLink, *os.File, error) {
	dev, ino, owned := identity(s.profile.identity)
	if !owned {
		return nil, nil, errors.New("demo profile is not owned by the user")
	}
	unix, child, err := inheritedSocketPair()
	if err != nil {
		return nil, nil, err
	}
	return &childLink{conn: unix, manifest: childManifest{ID: s.id, Root: s.profile.root, Device: dev, Inode: ino, Endpoints: s.policy.Endpoints()}}, child, nil
}

// inheritedSocketPair leaves one end as an inheritable file; the parent
// endpoint is managed by Go's network poller.
func inheritedSocketPair() (*net.UnixConn, *os.File, error) {
	// Other observers can start children concurrently. Do not let one
	// inherit an unrelated session descriptor in the socketpair/CLOEXEC gap.
	syscall.ForkLock.RLock()
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		for _, fd := range pair {
			syscall.CloseOnExec(fd)
		}
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, err
	}
	parent := os.NewFile(uintptr(pair[0]), "demo supervisor")
	child := os.NewFile(uintptr(pair[1]), "demo child")
	conn, err := net.FileConn(parent)
	parent.Close()
	if err != nil {
		child.Close()
		return nil, nil, err
	}
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		child.Close()
		return nil, nil, errors.New("demo control is not a Unix socket")
	}
	return unix, child, nil
}

func (l *childLink) Close() error { return l.conn.Close() }

func frame(r *bufio.Reader, v any) error {
	line, err := r.ReadSlice('\n')
	if err != nil || len(line) > maxChildFrame {
		return errors.New("invalid demo control frame")
	}
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		return errors.New("invalid demo control frame")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("invalid demo control frame")
	}
	return nil
}

func sendFrame(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil || len(data)+1 > maxChildFrame {
		return errors.New("invalid demo control frame")
	}
	data = append(data, '\n')
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func (l *childLink) handshake() error {
	if err := l.conn.SetDeadline(time.Now().Add(childHandshakeTime)); err != nil {
		return err
	}
	if err := sendFrame(l.conn, l.manifest); err != nil {
		return err
	}
	var ack string
	if err := frame(bufio.NewReaderSize(l.conn, maxChildFrame+1), &ack); err != nil || ack != l.manifest.ID {
		return errors.New("demo child did not authenticate the session")
	}
	return l.conn.SetDeadline(time.Time{})
}

// verifyChildProfile checks the exact owner-private tree handed to the child
// and the environment derived from it. It never opens the caller's settings.
func verifyChildProfile(m childManifest) error {
	root := m.Root
	if len(m.ID) != 26 || !filepath.IsAbs(root) || filepath.Clean(root) != root || !strings.HasPrefix(filepath.Base(root), "rimokon-demo-") {
		return errors.New("invalid demo session identity")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("invalid demo child profile")
	}
	dev, ino, owned := identity(info)
	if !owned || dev != m.Device || ino != m.Inode {
		return errors.New("invalid demo child profile")
	}
	for _, dir := range []string{"home", "config", "state", "cache", "data", "runtime", "tmp", "bin", "media", "config/rimokon"} {
		st, err := os.Lstat(filepath.Join(root, dir))
		if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
			return errors.New("invalid demo child profile")
		}
		if _, _, owned := identity(st); !owned {
			return errors.New("invalid demo child profile")
		}
	}
	st, err := os.Lstat(filepath.Join(root, "config", "rimokon", "config.toml"))
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		return errors.New("invalid demo child settings")
	}
	if _, _, owned := identity(st); !owned {
		return errors.New("invalid demo child settings")
	}
	parent := os.Environ()
	want := (&profile{root: root}).environment(parent)
	sort.Strings(parent)
	if !slices.Equal(parent, want) {
		return errors.New("invalid demo child environment")
	}
	return nil
}

type childControl struct {
	conn    *net.UnixConn
	request childRequest
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	close   sync.Once
}

// acceptChild is called before the normal Rimokon entry point, config or log.
// EOF on its authenticated control channel cancels the child session.
func acceptChild(fd *os.File) (*childControl, error) {
	if fd == nil {
		return nil, errors.New("missing private demo channel")
	}
	conn, err := net.FileConn(fd)
	fd.Close()
	if err != nil {
		return nil, errors.New("invalid private demo channel")
	}
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		return nil, errors.New("invalid private demo channel")
	}
	fail := func(err error) (*childControl, error) { unix.Close(); return nil, err }
	if err := unix.SetDeadline(time.Now().Add(childHandshakeTime)); err != nil {
		return fail(err)
	}
	reader := bufio.NewReaderSize(unix, maxChildFrame+1)
	var m childManifest
	if err := frame(reader, &m); err != nil {
		return fail(err)
	}
	if err := verifyChildProfile(m); err != nil {
		return fail(err)
	}
	policy, err := demomode.NewProfilePolicy(m.Endpoints, m.Root)
	if err != nil {
		return fail(err)
	}
	if m.CasterPID != 0 {
		if err := policy.BindCaster(m.CasterPID); err != nil {
			return fail(err)
		}
	}
	if err := demomode.Activate(policy); err != nil {
		return fail(err)
	}
	if err := sendFrame(unix, m.ID); err != nil {
		return fail(err)
	}
	if err := unix.SetDeadline(time.Time{}); err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	child := &childControl{conn: unix, request: m.Request, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(child.done)
		defer cancel()
		// The supervisor sends no more frames during a command. Any further
		// input or EOF ends the session, without an ambient fallback.
		reader.ReadByte()
	}()
	return child, nil
}

func (c *childControl) Context() context.Context { return c.ctx }

func (c *childControl) Close() {
	c.close.Do(func() { c.cancel(); c.conn.Close(); <-c.done })
}
