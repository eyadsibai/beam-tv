package discover

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"
)

// sweep asks every device on some networks something, over UDP: by multicast to group, and at
// each address on group's port, as a firewall lets in an answer only from an address that was
// asked. Either can be lost, so it's asked rounds times, every apart, and what comes is read
// from the first request on until wait after the last round began.
type sweep struct {
	group   netip.AddrPort
	ttl     int    // of what's sent by multicast
	port    int    // asks from this one when nothing else has it, and from any at 0
	taken   func() // called when something else has port, and the requests go from any
	packets [][]byte
	rounds  int
	every   time.Duration
	wait    time.Duration
}

const (
	// A socket sends this many requests. Linux keeps what's sent to an address nobody has for
	// 3 s (while it asks who has it), in the socket's send buffer, which is full at about 220:
	// with one socket for a network, its last addresses would never be asked
	socketHolds = 128
	// The requests to addresses go out this many at a time, sweepPause apart
	sweepBurst = 8
	sweepPause = 4 * time.Millisecond
	// How long a round goes on trying what the system has no room for. In a network of 1024
	// addresses that's the last few of them: Linux's list of who has which address is full
	sweepRetry = time.Second
)

// run asks, and hands got each datagram that comes from nets, one at a time. It returns when
// the time is up or ctx ends; with an error when not one request could be sent.
func (s sweep) run(ctx context.Context, nets []Network, got func(from netip.Addr, data []byte)) error {
	if len(s.packets) == 0 {
		return nil
	}
	start := time.Now()
	end := start.Add(time.Duration(s.rounds-1)*s.every + s.wait)
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		sent   bool
		failed error
	)
	note := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			sent = true
		} else if failed == nil {
			failed = err
		}
	}
	spawn := func(f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f()
		}()
	}
	for _, n := range nets {
		if !Allowed(n.Own.String()) {
			note(errOff)
			continue
		}
		port := 0
		if c, err := s.claim(ctx, n); err == nil {
			port = s.port
			spawn(func() { read(ctx, c, n, &mu, got) })
		} else if s.port != 0 && s.taken != nil {
			s.taken()
		}
		hosts, each := n.hosts(), max(1, socketHolds/len(s.packets))
		for r := range s.rounds {
			spawn(func() {
				if sleep(ctx, time.Until(start.Add(time.Duration(r)*s.every))) != nil {
					return
				}
				until := time.Now().Add(sweepRetry)
				for first := 0; first == 0 || first < len(hosts); first += each {
					c, err := s.listen(ctx, n, port)
					if err != nil {
						note(err)
						return
					}
					spawn(func() { read(ctx, c, n, &mu, got) })
					if first == 0 {
						for _, p := range s.packets {
							note(send(ctx, c, p, s.group, until))
						}
					}
					for i, h := range hosts[first:min(first+each, len(hosts))] {
						if i%sweepBurst == sweepBurst-1 && sleep(ctx, sweepPause) != nil || time.Now().After(until) {
							return
						}
						for _, p := range s.packets {
							note(send(ctx, c, p, netip.AddrPortFrom(h, s.group.Port()), until))
						}
					}
				}
			})
		}
	}
	wg.Wait()
	if sent {
		return nil
	}
	return failed
}

// claim takes s.port on this computer's address on n: an error when there's none to take, or
// something else has it. The sockets that ask share it with the one returned, and what comes to
// the port may come to any of them, so this one has to be read too. Sharing starts only once
// it's ours, so two searches at once never get each other's answers.
func (s sweep) claim(ctx context.Context, n Network) (*net.UDPConn, error) {
	if s.port == 0 {
		return nil, errNoPort
	}
	c, err := s.socket(ctx, n, s.port, false)
	if err != nil {
		return nil, err
	}
	rc, err := c.SyscallConn()
	if err == nil {
		var serr error
		err = rc.Control(func(fd uintptr) { serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort, 1) })
		err = errors.Join(err, serr)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

var errNoPort = errors.New("no port of its own")

// listen is a socket to ask n from: at port, which claim took, or at any for 0, as a device
// answers to the port that asked.
func (s sweep) listen(ctx context.Context, n Network, port int) (*net.UDPConn, error) {
	return s.socket(ctx, n, port, port != 0)
}

// socket is one on this computer's address on n, whose multicasts go out there.
func (s sweep) socket(ctx context.Context, n Network, port int, shared bool) (*net.UDPConn, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			if serr = syscall.SetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, n.Own.As4()); serr == nil {
				serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_TTL, s.ttl)
			}
			if serr == nil && shared {
				serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort, 1)
			}
		})
		return errors.Join(err, serr)
	}}
	c, err := lc.ListenPacket(ctx, "udp4", netip.AddrPortFrom(n.Own, uint16(port)).String())
	if err != nil {
		return nil, err
	}
	return c.(*net.UDPConn), nil
}

// read hands got what comes to c from n, until ctx ends, and closes c.
func read(ctx context.Context, c *net.UDPConn, n Network, mu *sync.Mutex, got func(netip.Addr, []byte)) {
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.SetReadDeadline(time.Unix(1, 0)) })()
	buf := make([]byte, 9000) // the largest mDNS message (RFC 6762, 17)
	for ctx.Err() == nil {
		size, from, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			sleep(ctx, 10*time.Millisecond) // an earlier request's error, say: the next may come
			continue
		}
		if a := from.Addr().Unmap(); n.Link.Contains(a) {
			mu.Lock()
			got(a, buf[:size])
			mu.Unlock()
		}
	}
}

var errOff = errors.New("BEAM_NO_DISCOVERY is set")

// send sends p to dst, trying again until then when the system has no room for it. With
// BEAM_NO_DISCOVERY only loopback gets anything (a multicast stays on the network of the
// address it's sent from, which run checks).
func send(ctx context.Context, c *net.UDPConn, p []byte, dst netip.AddrPort, until time.Time) error {
	if !dst.Addr().IsMulticast() && !Allowed(dst.Addr().String()) {
		return errOff
	}
	for {
		c.SetWriteDeadline(time.Now().Add(20 * time.Millisecond))
		_, err := c.WriteToUDPAddrPort(p, dst)
		if !noRoom(err) || time.Now().After(until) {
			return err
		}
		if sleep(ctx, 10*time.Millisecond) != nil {
			return err
		}
	}
}

// noRoom says whether a packet wasn't sent only because too much was waiting to be.
func noRoom(err error) bool {
	return errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, syscall.ENOBUFS) || errors.Is(err, syscall.ENOMEM)
}

// sleep waits for d, or until ctx ends, which it returns the error of.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
	return ctx.Err()
}
