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
	neighborCooldown    = 3 * time.Second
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
	probeBatch := func(batch []target, p int) (time.Time, bool) {
		var started sync.WaitGroup
		begun := 0
		for _, t := range batch {
			if ctx.Err() != nil {
				return time.Time{}, false
			}
			if !Allowed(t.addr.String()) {
				continue
			}
			if begun++; begun%knockBurst == 0 && sleep(ctx, knockPause) != nil {
				return time.Time{}, false
			}
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return time.Time{}, false
			}
			wg.Add(1)
			started.Add(1)
			go func() {
				defer func() { <-slots; wg.Done() }()
				if ctx.Err() != nil {
					started.Done()
					return
				}
				address := net.JoinHostPort(t.addr.String(), strconv.Itoa(p))
				// Signal at the dial boundary, not on completion. The
				// next batch must account for late-starting probes.
				started.Done()
				c, err := knock(ctx, "tcp4", address)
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
		started.Wait()
		return time.Now(), true
	}
	// Schedule the first port at every selected address before spending
	// slots on optional ports. A slow first batch can start its last
	// connections late; the next must cool down after those starts too.
	var lastStarted time.Time
	for b, batch := range all {
		begin := start.Add(time.Duration(b) * batchEvery)
		if b > 0 {
			// Include one pacing pause as margin for the handoff from
			// the start barrier to the actual dial call.
			if cooled := lastStarted.Add(neighborCooldown + knockPause); cooled.After(begin) {
				begin = cooled
			}
		}
		if sleep(ctx, time.Until(begin)) != nil {
			return found
		}
		var ok bool
		lastStarted, ok = probeBatch(batch, ports[0])
		if !ok {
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
	for b := len(all) - 1; b >= 0; b-- {
		if b != len(all)-1 {
			wg.Wait()
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= neighborCooldown {
				return found
			}
			if sleep(ctx, neighborCooldown) != nil {
				return found
			}
		}
		for _, p := range ports[1:] {
			if _, ok := probeBatch(all[b], p); !ok {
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
