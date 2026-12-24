package discover

import (
	"context"
	"net/netip"
	"sync"
	"time"
)

// againFor is how long a device whose address changed is looked for, asking what answers included.
const againFor = 2 * time.Second

// maxAgain is how many devices are asked whether they're the one: more than a home has of a kind.
const maxAgain = 32

// SamsungAgain looks for the Samsung TV that is says it is, among those on this computer's networks: its
// address, or "". The question goes out by multicast alone, not to each address as when setup looks,
// for a command waits for the answer. Nothing is asked when Off.
func SamsungAgain(ctx context.Context, is func(ctx context.Context, host string) bool) string {
	nets, err := Networks()
	if err != nil {
		return ""
	}
	s := ssdpSweep
	s.port = CastingPort() // the one a firewall may have open for a TV
	s.packets = [][]byte{searchRequest("urn:samsung.com:device:RemoteControlReceiver:1")}
	return lookAgain(ctx, nets, s, func([]byte) bool { return true }, is)
}

// lookAgain asks nets by s's multicast, and gives the first address that answered with what may says it may
// be, and that is says it is.
func lookAgain(ctx context.Context, nets []Network, s sweep, may func(answer []byte) bool, is func(ctx context.Context, host string) bool) string {
	ctx, cancel := context.WithTimeout(ctx, againFor)
	defer cancel()
	s.rounds, s.wait = 2, againFor
	group := make([]Network, len(nets))
	for i, n := range nets {
		n.groupOnly = true
		group[i] = n
	}
	var asking sync.WaitGroup
	found := make(chan string, maxAgain)
	asked := map[netip.Addr]bool{}
	s.run(ctx, group, func(from netip.Addr, data []byte) {
		if asked[from] || len(asked) == maxAgain || !may(data) {
			return
		}
		asked[from] = true
		asking.Add(1)
		go func() {
			defer asking.Done()
			if is(ctx, from.String()) {
				found <- from.String()
				cancel()
			}
		}()
	})
	cancel()
	asking.Wait()
	select {
	case host := <-found:
		return host
	default:
		return ""
	}
}
