package discover

import (
	"context"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// A TV on cable and Wi-Fi has two addresses on one network, and may answer a search from one
// while it names its description at the other (#246). Its description is fetched only from the
// address that answered, so that no device can send Beam to another; so such a TV is found at
// the other address only once that's shown to be the same device:
//
//  1. the address is a plain IPv4 address on the network the answer came from, and not this
//     computer's own;
//  2. a search sent there alone, from its own ephemeral socket, gets an answer with the same
//     device id (USN) on that socket, from either address. The confirmation port is distinct
//     from the casting port, so late replies sent there during discovery don't count;
//  3. the description there gives that device id too (UDN), fetched as any other is.

// moving is a device that answered from one address and named its description at another.
type moving struct {
	n         Network
	from, at  netip.Addr
	h         *heard
	sure      bool        // a matching answer from either address (2)
	confirmed *heard      // all of at's own service replies
	known     bool        // at already answered initial discovery
	desc      description // what at says it is, once it said h.id (3)
	moved     bool
}

// relocate moves each device in said that answered from one address and named its description at
// another to that address, once it's shown to be the same device. The descriptions it fetched
// are returned by address, to use instead of asking again.
func relocate(ctx context.Context, nets []Network, said map[netip.Addr]*heard) map[netip.Addr]description {
	var all []*moving
	for from, h := range said {
		if m := movingTo(nets, from, h); m != nil {
			m.known = said[m.at] != nil
			all = append(all, m)
		}
	}
	if len(all) == 0 {
		return nil
	}
	confirm(ctx, all)
	var wg sync.WaitGroup
	for _, m := range all {
		if !m.sure {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := ask(ctx, m.h.location, m.at)
			if slices.Contains(udns(py.DecodeIgnore(body)), m.h.id) {
				m.desc, m.moved = describe(body), true
			}
		}()
	}
	wg.Wait()
	described := map[netip.Addr]description{}
	for _, m := range all {
		if !m.moved {
			continue // it stays where it answered from, as it was
		}
		if had := said[m.at]; had != nil { // it answered from there too: that's its own word
			if had.location == m.h.location {
				described[m.at] = m.desc
			}
		} else {
			// Prefer the target's own service replies. A two-address device
			// that only answers from its original address uses that answer
			// after the matching USN and description UDN checks.
			h := m.confirmed
			if h == nil {
				h = m.h
			}
			h.location, h.id = m.h.location, m.h.id
			said[m.at] = h
			described[m.at] = m.desc
		}
		delete(said, m.from)
	}
	return described
}

// movingTo is the device that answered from from as h tells, when its description is at another
// address it may be found at (1); else nil.
func movingTo(nets []Network, from netip.Addr, h *heard) *moving {
	if h.location == "" || h.id == "" {
		return nil
	}
	u, err := url.Parse(h.location)
	if err != nil || u.Scheme != "http" {
		return nil
	}
	at, err := netip.ParseAddr(u.Hostname())
	if err != nil || !at.Is4() || at.String() != u.Hostname() || at == from {
		return nil
	}
	for _, n := range nets {
		if n.Own == at {
			return nil
		}
	}
	for _, n := range nets {
		if n.Link.Contains(from) && n.Link.Contains(at) {
			return &moving{n: n, from: from, at: at, h: h}
		}
	}
	return nil
}

// confirm asks the address each device's description is at, alone, for what SSDP finds: one
// that answers from either address with the device's id confirms it (2). It uses a
// fresh socket, and stops asking once every candidate is confirmed. For a target
// absent from the original search, allow one SSDP response window (MX: 1) to
// collect its service replies, including those with other USNs.
func confirm(ctx context.Context, all []*moving) {
	s := ssdpSweep
	castingPort := CastingPort()
	var packets [][]byte
	for _, t := range searchTargets {
		packets = append(packets, searchRequest(t))
	}
	byNet := map[Network][]*moving{}
	for _, m := range all {
		byNet[m.n] = append(byNet[m.n], m)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.rounds-1)*s.every+s.wait)
	defer cancel()
	var wg sync.WaitGroup
	for n, ms := range byNet {
		c, err := s.confirmationSocket(ctx, n, castingPort)
		if err != nil {
			continue
		}
		var mu sync.Mutex
		left := len(ms)
		answered := make(chan struct{})
		hearing, done := context.WithCancel(ctx)
		collect := slices.ContainsFunc(ms, func(m *moving) bool { return !m.known })
		wg.Add(2)
		go func() {
			defer wg.Done()
			read(hearing, c, n, &mu, func(a netip.Addr, data []byte) {
				id := deviceID(data)
				for _, m := range ms {
					if a == m.at {
						if m.confirmed == nil {
							m.confirmed = &heard{}
						}
						m.confirmed.add(data)
					}
					if !m.sure && id == m.h.id && (a == m.at || a == m.from) {
						m.sure = true
						if left--; left == 0 {
							close(answered)
						}
					}
				}
			})
		}()
		go func() {
			defer wg.Done()
			defer done()
			for r := range s.rounds {
				until := time.Now().Add(sweepRetry)
				for _, m := range ms {
					for _, p := range packets {
						send(hearing, c, p, netip.AddrPortFrom(m.at, s.group.Port()), until)
					}
				}
				var next <-chan time.Time
				if r+1 < s.rounds {
					next = time.After(s.every)
				}
				select {
				case <-answered:
					if collect {
						_ = sleep(hearing, min(time.Second, s.wait))
					}
					return
				case <-hearing.Done():
					return
				case <-next:
				}
			}
		}()
	}
	wg.Wait()
}

func (s sweep) confirmationSocket(ctx context.Context, n Network, castingPort int) (*net.UDPConn, error) {
	c, err := s.listen(ctx, n, 0)
	if err != nil || c.LocalAddr().(*net.UDPAddr).Port != castingPort {
		return c, err
	}
	// A configured casting port can be in the system's ephemeral range. Keep
	// it bound until the next socket has a different port.
	defer c.Close()
	return s.listen(ctx, n, 0)
}
