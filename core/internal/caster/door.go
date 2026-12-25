package caster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// door is one listener, shared by those that need its address.
type door struct {
	listener net.Listener
	server   *http.Server
	users    int
	close    context.CancelFunc // ends doorClosed
}

// shutdown waits for Accept to end. It must run outside Server.mu, which Accept
// can need to check whether the connecting TV is admitted.
func (d *door) shutdown() {
	if d != nil {
		d.server.Close()
		d.close()
	}
}

// doorClosed is, in a request's context, the one that's done when the request's door closes. The
// request's own is done sooner: once its TV has no more to say, though it may still read.
type doorClosed struct{}

// guarded turns strangers away as they connect, before they've sent a word to keep.
type guarded struct {
	net.Listener
	s *Server
}

func (g guarded) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ip, _, _ := net.SplitHostPort(c.RemoteAddr().String())
		if ip = plainIP(ip); g.s.admits(ip) {
			return c, nil
		}
		if g.s.Debug { // a TV that asks from another address than the one it was given shows here
			g.s.log("", "refused "+ip+", which isn't a TV being cast to")
		}
		go func() {
			defer c.Close()
			c.SetDeadline(time.Now().Add(time.Second))
			io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			io.CopyN(io.Discard, c, 64<<10) // closed with its request unread, it might lose the answer
		}()
	}
}

// CannotListen is an address the server couldn't listen on.
type CannotListen struct {
	Address string
	Port    int
	Err     error
	holder  holder // when the port is taken
}

// Error says who has the port, and how to go on. Beam never takes another port by itself: the
// firewall lets TVs reach this one only.
func (e *CannotListen) Error() string {
	why, ok := py.OSError(e.Err)
	if !ok {
		why = e.Err.Error()
	}
	text := fmt.Sprintf("can't listen on %s port %d (%s)", e.Address, e.Port, why)
	if !errors.Is(e.Err, syscall.EADDRINUSE) {
		return text
	}
	if e.holder.pid == 0 {
		text += "; is something else casting? Stop it"
	} else {
		text += ": " + e.holder.String() + " has the port. Stop it"
	}
	return text + ", or set DLNA_PORT to a free port and run: cast quit; rimokon firewall"
}

func (e *CannotListen) Unwrap() error { return e.Err }

// Open lets a TV in: its addresses, at this computer's address that faces it, which has to be
// one address and not all of them. The returned base is what the TV's links start with. done
// lets go of both; the last one closes the door, and with it what's still being sent there.
func (s *Server) Open(facing string, tv []string) (base string, done func(), err error) {
	return s.openFor("", "", facing, tv)
}

func (s *Server) openFor(name, host, facing string, tv []string) (base string, done func(), err error) {
	if demo := demomode.Active(); demo != nil {
		host := demo.Endpoints().LGControl.Addr().String()
		if facing != host || len(tv) != 1 || tv[0] != host {
			return "", nil, demomode.ErrOutside
		}
	}
	base, done, err = s.letTV(name, host, facing, tv)
	return base, done, withHolder(err)
}

// withHolder adds who has the port. It can take seconds to find out, so nothing waits for it.
func withHolder(err error) error {
	var failed *CannotListen
	if errors.As(err, &failed) && errors.Is(failed.Err, syscall.EADDRINUSE) {
		failed.holder = portHolder(failed.Address, failed.Port)
	}
	return err
}

func (s *Server) letTV(name, host, facing string, tv []string) (base string, done func(), err error) {
	// The local override belongs to the selected owner, even if a
	// hostname resolved to more than one listener allow-list address.
	choice := preference(name, host)
	for _, ip := range tv {
		var blocked bool
		if name == "" && host == "" {
			blocked = route.Remote(ip)
		} else {
			blocked = route.To(ip, choice).Remote()
		}
		if blocked {
			return "", nil, route.ErrMedia
		}
	}
	ip, err := netip.ParseAddr(facing)
	// Without its zone: "::%lo" is every address too, and IsUnspecified says it isn't
	if ip = ip.WithZone("").Unmap(); err != nil || ip.IsUnspecified() || ip.IsMulticast() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return "", nil, errors.New("can't tell which of this computer's addresses the TV can reach")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	closeDoor, err := s.open(facing)
	if err != nil {
		return "", nil, err
	}
	if s.tvs == nil {
		s.tvs = map[string]int{}
	}
	tv = slices.Clone(tv)
	for i, ip := range tv {
		tv[i] = plainIP(ip)
		s.tvs[tv[i]]++
	}
	return "http://" + net.JoinHostPort(facing, strconv.Itoa(s.port())), sync.OnceFunc(func() {
		s.mu.Lock()
		for _, ip := range tv {
			if s.tvs[ip]--; s.tvs[ip] == 0 {
				delete(s.tvs, ip)
			}
		}
		last := closeDoor()
		s.mu.Unlock()
		last.shutdown()
	}), nil
}

// open listens on an address, or counts one more user of it. The release
// callback runs under s.mu and returns the last user's door for shutdown.
func (s *Server) open(address string) (release func() *door, err error) {
	demo := demomode.Active()
	if demo != nil && (s.Port != 0 || address != demo.Endpoints().LGControl.Addr().String()) {
		return nil, demomode.ErrOutside
	}
	d := s.doors[address]
	if d == nil {
		// This address alone, never every one of them
		var l net.Listener
		var err error
		port := s.Port
		if len(s.doors) != 0 {
			port = s.port()
		}
		if everyAddressToo && port != 0 {
			err = heldOnEveryAddress(address, port)
		}
		if err == nil {
			network := "tcp"
			if demo != nil {
				network = "tcp4"
			}
			l, err = net.Listen(network, net.JoinHostPort(address, strconv.Itoa(port)))
		}
		if err != nil {
			return nil, &CannotListen{Address: address, Port: port, Err: err}
		}
		if demo != nil {
			if err := demo.RegisterMedia(l.(*net.TCPListener)); err != nil {
				l.Close()
				return nil, err
			}
		}
		if port == 0 {
			s.boundPort.Store(int32(l.Addr().(*net.TCPAddr).Port))
		}
		ended, end := context.WithCancel(context.Background())
		d = &door{listener: l, close: end, server: &http.Server{Handler: s, ErrorLog: log.New(io.Discard, "", 0),
			ReadHeaderTimeout: cmp.Or(s.headerTime, 10*time.Second), MaxHeaderBytes: 16 << 10, // a TV's are a few hundred bytes
			BaseContext: func(net.Listener) context.Context {
				return context.WithValue(context.Background(), doorClosed{}, ended)
			}}}
		if s.doors == nil {
			s.doors = map[string]*door{}
		}
		s.doors[address] = d
		go d.server.Serve(guarded{l, s})
	}
	d.users++
	return func() *door {
		if d.users--; d.users == 0 {
			delete(s.doors, address)
			if demo != nil {
				if err := demo.ClearMedia(d.listener.(*net.TCPListener)); err != nil {
					s.log("WARN", "could not retire the demo media listener")
				}
			}
			// Free the port before another caller can try to open the same address.
			d.listener.Close()
			return d
		}
		return nil
	}, nil
}

// everyAddressToo is whether a door looks first for another program that listens on every
// address with its port. macOS lets a listener with SO_REUSEADDR, as Go's always are, have one
// address while another program has them all: the TV's connections there would come here, and
// neither would say a word. Linux refuses it itself, and there the look would find a door of
// this server's on another address.
var everyAddressToo = runtime.GOOS == "darwin"

// lookAgainAfter is how long a look that found the port taken waits to look once more: another
// program's look holds it for a moment too, and a listener is still there.
const lookAgainAfter = 20 * time.Millisecond

// heldOnEveryAddress is EADDRINUSE when another program listens on every address of address's
// kind (IPv4 or IPv6) with the port: what binding a socket there says, with
// SO_REUSEADDR as the listener would have it, so that a connection that's still closing isn't in
// the way. Nothing is listened on. An error that doesn't tell is none: listening says it then.
func heldOnEveryAddress(address string, port int) error {
	return heldOnEveryAddressWithWait(address, port, func() { time.Sleep(lookAgainAfter) })
}

// The wait separates the two real binds and is injectable for a test that
// holds the first probe's port. Production always waits lookAgainAfter.
func heldOnEveryAddressWithWait(address string, port int, waitBeforeRetry func()) error {
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return nil
	}
	family, all := syscall.AF_INET, syscall.Sockaddr(&syscall.SockaddrInet4{Port: port})
	if ip = ip.Unmap(); ip.Is6() {
		family, all = syscall.AF_INET6, &syscall.SockaddrInet6{Port: port}
	}
	syscall.ForkLock.RLock() // as the net package does: not to be passed to a program started meanwhile
	fd, err := syscall.Socket(family, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil
	}
	defer syscall.Close(fd)
	if syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1) != nil ||
		family == syscall.AF_INET6 && syscall.SetsockoptInt(fd, syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, 1) != nil {
		return nil
	}
	err = syscall.Bind(fd, all)
	if errors.Is(err, syscall.EADDRINUSE) {
		waitBeforeRetry()
		err = syscall.Bind(fd, all) // a failed bind leaves the socket as it was
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return os.NewSyscallError("bind", err)
	}
	return nil
}
