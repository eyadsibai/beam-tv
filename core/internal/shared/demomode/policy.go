// Package demomode defines the network boundary of a private Rimokon demonstration.
package demomode

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// Endpoints are the simulator listeners owned by one demonstration. Their
// addresses and ports are immutable after the session starts.
type Endpoints struct {
	LGSSAP, LGTLS, LGDIAL, LGControl, Speaker netip.AddrPort
}

func (e Endpoints) all() []netip.AddrPort {
	return []netip.AddrPort{e.LGSSAP, e.LGTLS, e.LGDIAL, e.LGControl, e.Speaker}
}

func validEndpoint(addr netip.AddrPort) bool {
	return addr.Addr().Is4() && addr.Addr().IsLoopback() && addr.Port() != 0
}

// Policy accepts only the session's explicit numeric loopback endpoints. A
// media listener is registered while the caster owns it, and retired with it.
type Policy struct {
	endpoints                   Endpoints
	root                        string
	rootIdentity, mediaIdentity os.FileInfo
	casterPID                   int // set before activation, from the authenticated supervisor
	mu                          sync.RWMutex
	media                       *net.TCPListener
	mediaAddr                   netip.AddrPort
	registration                MediaRegistration
}

func NewPolicy(endpoints Endpoints) (*Policy, error) {
	seen := make(map[netip.AddrPort]bool)
	for _, addr := range endpoints.all() {
		if !validEndpoint(addr) || seen[addr] {
			return nil, errors.New("invalid or duplicate demo endpoint")
		}
		seen[addr] = true
	}
	return &Policy{endpoints: endpoints}, nil
}

// NewProfilePolicy also pins the private directory that contains the selected
// media. Its caller has already authenticated the owner-private session tree.
func NewProfilePolicy(endpoints Endpoints, root string) (*Policy, error) {
	p, err := NewPolicy(endpoints)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, errors.New("invalid demo profile root")
	}
	rootID, err := os.Lstat(root)
	if err != nil || !rootID.IsDir() || rootID.Mode().Perm() != 0700 {
		return nil, errors.New("invalid private demo profile directory")
	}
	mediaID, err := os.Lstat(filepath.Join(root, "media"))
	if err != nil || !mediaID.IsDir() || mediaID.Mode().Perm() != 0700 {
		return nil, errors.New("invalid private demo media directory")
	}
	p.root, p.rootIdentity, p.mediaIdentity = root, rootID, mediaID
	return p, nil
}

func (p *Policy) ProfileRoot() string { return p.root }

// BindCaster identifies the supervisor-owned service before a command child is
// activated. The service is never found through an ambient daemon socket.
func (p *Policy) BindCaster(pid int) error {
	if pid < 2 || p.casterPID != 0 {
		return ErrOutside
	}
	p.casterPID = pid
	return nil
}

func (p *Policy) CasterPID() int { return p.casterPID }

// CasterDir refuses the normal runtime fallback and linked session paths.
// Only the service itself may create the private control directory.
func (p *Policy) CasterDir(create bool) (string, error) {
	root, err := os.Lstat(p.root)
	if err != nil || p.rootIdentity == nil || !root.IsDir() || !os.SameFile(root, p.rootIdentity) {
		return "", ErrOutside
	}
	private := func(path string) bool {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			return false
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		return ok && stat.Uid == uint32(os.Getuid())
	}
	runtime := filepath.Join(p.root, "runtime")
	if !private(runtime) {
		return "", ErrOutside
	}
	dir := filepath.Join(runtime, "cast")
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
	}
	if !private(dir) {
		return "", ErrOutside
	}
	return dir, nil
}

// AllowsMediaFile checks only the embedded clip, never a caller-selected
// path or a symlink to a file outside the private media directory.
func (p *Policy) AllowsMediaFile(path string) bool {
	if p.root == "" || path != filepath.Join(p.root, "media", "sample.mp4") {
		return false
	}
	root, err := os.Lstat(p.root)
	if err != nil || !root.IsDir() || !os.SameFile(root, p.rootIdentity) {
		return false
	}
	media, err := os.Lstat(filepath.Join(p.root, "media"))
	if err != nil || !media.IsDir() || !os.SameFile(media, p.mediaIdentity) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && (info.Mode().Perm() == 0400 || info.Mode().Perm() == 0600)
}

func (p *Policy) Endpoints() Endpoints { return p.endpoints }

func (p *Policy) simulator(addr netip.AddrPort) bool {
	for _, owned := range p.endpoints.all() {
		if addr == owned {
			return true
		}
	}
	return false
}

// MediaRegistration transfers the actual caster listener to its supervisor.
// The supervisor can then authorize its simulated TV's fetches without trusting
// an address supplied by a command, and retains the endpoint until retirement.
type MediaRegistration interface {
	Register(*net.TCPListener) error
	Clear() error
}

// AttachMediaRegistration is called once, before the caster opens a listener.
func (p *Policy) AttachMediaRegistration(reg MediaRegistration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if reg == nil || p.registration != nil || p.media != nil {
		return errors.New("demo media registration is already configured or invalid")
	}
	p.registration = reg
	return nil
}

// RegisterMedia accepts the actual listener rather than a caller-provided
// host string. Its owner must clear the registration before closing it.
func listenerOpen(listener *net.TCPListener) bool {
	if listener == nil {
		return false
	}
	raw, err := listener.SyscallConn()
	if err != nil {
		return false
	}
	accepting := false
	err = raw.Control(func(fd uintptr) {
		value, err := syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_ACCEPTCONN)
		accepting = err == nil && value == 1
	})
	return err == nil && accepting
}

func (p *Policy) RegisterMedia(listener *net.TCPListener) error {
	if !listenerOpen(listener) {
		return errors.New("missing demo media listener")
	}
	bound := listener.Addr().(*net.TCPAddr).AddrPort()
	addr := netip.AddrPortFrom(bound.Addr().Unmap(), bound.Port())
	if !validEndpoint(addr) || p.simulator(addr) {
		return errors.New("invalid demo media listener")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.media != nil {
		if p.media == listener {
			return nil
		}
		return errors.New("demo media listener is already registered")
	}
	if p.registration != nil {
		if err := p.registration.Register(listener); err != nil {
			return err
		}
	}
	p.media, p.mediaAddr = listener, addr
	return nil
}

func (p *Policy) ClearMedia(listener *net.TCPListener) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if listener != nil && p.media == listener {
		p.media, p.mediaAddr = nil, netip.AddrPort{}
		if p.registration != nil {
			return p.registration.Clear()
		}
	}
	return nil
}

func (p *Policy) mediaEndpoint(addr netip.AddrPort) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.mediaAddr == addr && listenerOpen(p.media)
}

func canonicalEndpoint(address string) (netip.AddrPort, bool) {
	addr, err := netip.ParseAddrPort(address)
	return addr, err == nil && validEndpoint(addr) && addr.String() == address
}

func (p *Policy) AllowsTCP(address string) bool {
	addr, ok := canonicalEndpoint(address)
	return ok && (p.simulator(addr) || p.mediaEndpoint(addr))
}

func (p *Policy) AllowsHost(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.String() != host || !addr.Is4() || !addr.IsLoopback() {
		return false
	}
	for _, owned := range p.endpoints.all() {
		if addr == owned.Addr() {
			return true
		}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return addr == p.mediaAddr.Addr() && listenerOpen(p.media)
}

func safeURL(u *url.URL) bool {
	return u != nil && u.User == nil && u.Fragment == "" && u.Opaque == ""
}

func (p *Policy) AllowsURL(u *url.URL) bool {
	if !safeURL(u) {
		return false
	}
	switch u.Scheme {
	case "http", "https", "ws", "wss":
		return p.AllowsTCP(u.Host)
	default:
		return false
	}
}

func (p *Policy) AllowsMedia(u *url.URL) bool {
	if !safeURL(u) || u.Scheme != "http" {
		return false
	}
	addr, ok := canonicalEndpoint(u.Host)
	return ok && p.mediaEndpoint(addr)
}
