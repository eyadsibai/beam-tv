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
	if len(all) == 0 || len(ports) == 0 {
		return found
	}
	probeBatch := func(batch []target, p int) bool {
		begun := 0
		for _, t := range batch {
			if ctx.Err() != nil {
				return false
			}
			if !Allowed(t.addr.String()) {
				continue
			}
			if begun++; begun%knockBurst == 0 && sleep(ctx, knockPause) != nil {
				return false
			}
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return false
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
		return true
	}
	// Schedule the first port at every selected address before spending
	// slots on optional ports. Follow UDP's original batch spacing.
	for b, batch := range all {
		begin := start.Add(time.Duration(b) * batchEvery)
		if sleep(ctx, time.Until(begin)) != nil || !probeBatch(batch, ports[0]) {
			return found
		}
	}
	if len(ports) == 1 {
		return found
	}
	// Optional probes reuse the current batch's addresses. Returning to an
	// earlier set while this batch's unresolved neighbors are still in the
	// cache would exceed the directed-address cap in a three-second window.
	// Wait for the current attempts and the neighbor cooldown, only if the
	// optional probe budget permits. In-flight ports can still overlap.
	const cooldown = 3 * time.Second
	for b := len(all) - 1; b >= 0; b-- {
		if b != len(all)-1 {
			wg.Wait()
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= cooldown {
				return found
			}
			if sleep(ctx, cooldown) != nil {
				return found
			}
		}
		for _, p := range ports[1:] {
			if !probeBatch(all[b], p) {
				return found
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
