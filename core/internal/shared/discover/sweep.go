package discover

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

// sweep asks every device on some networks something, over UDP: by multicast to group, and at
// each address on group's port, as a firewall lets in an answer only from an address that was
// asked. Either can be lost, so it's asked rounds times, every apart, and what comes is read
// from the first request on until wait after the last round began. More addresses than
// askedAtOnce are asked in two batches (batches), batchEvery apart, so a search spanning two batches takes
// that much longer: 7.4 s where a single batch takes 3.4.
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
	// The requests to addresses go out this many at a time, sweepPause apart by the clock
	// (nextBurst)
	sweepBurst = 8
	sweepPause = 4 * time.Millisecond
	maxBatches = 2
)

// Linux keeps one list of who has which address for the whole computer, 1024 long. An address
// nobody has is on it for 3 s after it's asked, so a search of a large network could fill it,
// and no program could reach a new address on the network then. So at most askedAtOnce
// addresses, of all the networks together, are asked in any 3 s: the last round of a batch
// begins 0.6 s after the first and goes on for sweepRetry at most, and 3 s later comes the
// next batch.
var (
	askedAtOnce = 512
	batchEvery  = 4 * time.Second
	// How long a round goes on, trying again what the system has no room for
	sweepRetry = 400 * time.Millisecond
)

// sweepSleep pauses between the requests of a round; tests replace it with one that wakes late.
var sweepSleep = sleep

// target is an address to ask, and which of the networks it's on.
type target struct {
	addr netip.Addr
	nets []int
}

// batches are the addresses on nets to ask, each once, though two of this computer's
// interfaces are on one network; those of the networks by turns. Never this computer's own.
// left is how many more there are than maxBatches hold, which only the multicast asks.
func batches(nets []Network) (all [][]target, left int) {
	var (
		hosts = make([][]netip.Addr, len(nets))
		at    = map[netip.Addr]int{}
		asked []target
		most  int
	)
	for _, n := range nets {
		if !n.far {
			at[n.Own] = -1
		}
	}
	for i, n := range nets {
		hosts[i] = n.hosts()
		most = max(most, len(hosts[i]))
	}
	for k := range most {
		for i, h := range hosts {
			if k >= len(h) {
				continue
			}
			a := h[(nets[i].start+k)%len(h)]
			if j, had := at[a]; !had {
				at[a] = len(asked)
				asked = append(asked, target{a, []int{i}})
			} else if j >= 0 {
				asked[j].nets = append(asked[j].nets, i)
			}
		}
	}
	left = max(0, len(asked)-maxBatches*askedAtOnce)
	// If all the addresses fit, start near this computer. When there are
	// too many in all, keep the rotating order so repeated searches can
	// reach addresses outside the first subnet.
	if left == 0 {
		near := func(t target) bool {
			return slices.ContainsFunc(t.nets, func(i int) bool {
				return netip.PrefixFrom(nets[i].Own, 24).Contains(t.addr)
			})
		}
		slices.SortStableFunc(asked, func(a, b target) int {
			aNear, bNear := near(a), near(b)
			switch {
			case aNear == bNear:
				return 0
			case aNear:
				return -1
			default:
				return 1
			}
		})
	}
	return slices.Collect(slices.Chunk(asked[:len(asked)-left], askedAtOnce)), left
}

// round is whom to ask on each of count networks in round r of rounds. Each starts at another
// place in the batch, so if there's no time for the last ones, they're others in the next. An
// address on two networks is asked from one and then the other: that may not be the same
// network but another with the same addresses, and macOS sends by the interface asked from.
func round(batch []target, count, r, rounds int) [][]netip.Addr {
	ask := make([][]netip.Addr, count)
	for i := range batch {
		t := batch[(i+r*len(batch)/rounds)%len(batch)]
		n := t.nets[r%len(t.nets)]
		ask[n] = append(ask[n], t.addr)
	}
	return ask
}

// run asks, and hands got each datagram that comes from nets, one at a time. It returns when
// the time is up or ctx ends; with an error when not one request could be sent. data is got's
// only until it returns: the next datagram goes in the same place.
func (s sweep) run(ctx context.Context, nets []Network, got func(from netip.Addr, data []byte)) error {
	if demomode.Active() != nil {
		return demomode.ErrOutside
	}
	if len(s.packets) == 0 {
		return nil
	}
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
	var on []Network
	for _, n := range nets {
		if err := n.check(); err != nil {
			note(err)
		} else if !Allowed(n.Own.String()) {
			note(errOff)
		} else {
			on = append(on, n)
		}
	}
	if len(on) == 0 {
		return failed
	}
	all, _ := batches(on)
	if len(all) == 0 { // no addresses, but there's the multicast
		all = [][]target{nil}
	}
	start := time.Now()
	ctx, cancel := context.WithDeadline(ctx, start.Add(
		time.Duration(len(all)-1)*batchEvery+time.Duration(s.rounds-1)*s.every+s.wait))
	defer cancel()
	ports := make([]int, len(on)) // to ask from on each: s.port, or any (0)
	for i, n := range on {
		if c, err := s.claim(ctx, n); err == nil {
			ports[i] = s.port
			spawn(func() { read(ctx, c, n, &mu, got) })
		} else if errors.Is(err, syscall.EADDRINUSE) && s.taken != nil {
			s.taken()
		}
	}
	each := max(1, socketHolds/len(s.packets))
	for b, batch := range all {
		for r := range s.rounds {
			begin := start.Add(time.Duration(b)*batchEvery + time.Duration(r)*s.every)
			for i, hosts := range round(batch, len(on), r, s.rounds) {
				n := on[i]
				if b > 0 && len(hosts) == 0 {
					continue
				}
				spawn(func() {
					if sleep(ctx, time.Until(begin)) != nil {
						return
					}
					until := begin.Add(sweepRetry)
					var burst time.Time
					for first := 0; first == 0 || first < len(hosts); first += each {
						c, err := s.listen(ctx, n, ports[i])
						if err != nil {
							note(err)
							return
						}
						spawn(func() { read(ctx, c, n, &mu, got) })
						if first == 0 && b == 0 && !n.far {
							for _, p := range s.packets {
								note(send(ctx, c, p, s.group, until))
							}
						}
						if first == 0 {
							burst = time.Now()
						}
						for i, h := range hosts[first:min(first+each, len(hosts))] {
							if i%sweepBurst == sweepBurst-1 {
								burst = nextBurst(burst, time.Now(), sweepPause)
								if sweepSleep(ctx, time.Until(burst)) != nil {
									return
								}
							}
							if time.Now().After(until) {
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
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if demomode.Active() != nil {
		return demomode.ErrOutside
	}
	if !dst.Addr().IsMulticast() && !Allowed(dst.Addr().String()) {
		return errOff
	}
	return again(ctx, until, func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		deadline := time.Now().Add(20 * time.Millisecond)
		if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
			deadline = end
		}
		c.SetWriteDeadline(deadline)
		_, err := c.WriteToUDPAddrPort(p, dst)
		return err
	})
}

// again does try until there's room, or until then.
func again(ctx context.Context, until time.Time, try func() error) error {
	for {
		err := try()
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
