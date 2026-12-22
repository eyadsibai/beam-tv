package discover

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// The ports TVs are controlled at, which tell of one that answers no search.
const (
	lgPort      = 3001
	samsungPort = 8001
	androidPort = 6466
)

const (
	// Long enough for a lost first request: TCP sends it again after a second
	knockWait = 1300 * time.Millisecond
	// Pace socket creation in bursts, with an independent concurrency cap
	knockBurst          = 8
	knockPause          = 4 * time.Millisecond
	maxKnockConnections = 256
)

// knock connects to a port; tests replace it.
var knock = netdial.Dialer{Timeout: knockWait}.DialContext

// openPorts are which of ports each device on nets has open, by its address. It asks the same
// addresses as the UDP sweep, with bounded concurrent connections. Ports are tried
// in priority order across the same address batches.
func openPorts(ctx context.Context, nets []Network, ports ...int) map[netip.Addr]map[int]bool {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		found = map[netip.Addr]map[int]bool{}
		slots = make(chan struct{}, knocksAtOnce())
		start = time.Now()
	)
	all, _ := batches(nets)
	defer wg.Wait()
	// Schedule the first port at every selected address before spending
	// slots on optional ports. The first pass follows UDP's batch spacing;
	// later passes use the same absolute start times, already elapsed.
	// In-flight connections can overlap, including on small networks.
	for _, p := range ports {
		for b, batch := range all {
			begin := start.Add(time.Duration(b) * batchEvery)
			if sleep(ctx, time.Until(begin)) != nil {
				return found
			}
			begun := 0
			for _, t := range batch {
				if ctx.Err() != nil {
					return found
				}
				if !Allowed(t.addr.String()) {
					continue
				}
				if begun++; begun%knockBurst == 0 && sleep(ctx, knockPause) != nil {
					return found
				}
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return found
				}
				wg.Add(1)
				go func() {
					defer func() { <-slots; wg.Done() }()
					if ctx.Err() != nil {
						return
					}
					c, err := knock(ctx, "tcp4", net.JoinHostPort(t.addr.String(), strconv.Itoa(p)))
					if err != nil {
						return
					}
					c.Close()
					mu.Lock()
					defer mu.Unlock()
					if found[t.addr] == nil {
						found[t.addr] = map[int]bool{}
					}
					found[t.addr][p] = true
				}()
			}
		}
	}
	return found
}

// knocksAtOnce bounds simultaneous TCP sockets and leaves room for UDP sweeps.
func knocksAtOnce() int {
	var l syscall.Rlimit
	most := min(maxKnockConnections, 3*askedAtOnce)
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &l) != nil || l.Cur > uint64(most+256) {
		return most
	}
	return max(1, min(most, int(l.Cur)-256))
}
