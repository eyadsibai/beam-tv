package discover

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"sync"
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
	knocking  = 256 // at a time
)

// knock connects to a port; tests replace it.
var knock = netdial.Dialer{Timeout: knockWait}.DialContext

// openPorts are which of ports each device on nets has open, by its address.
func openPorts(ctx context.Context, nets []Network, ports ...int) map[netip.Addr]map[int]bool {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		found = map[netip.Addr]map[int]bool{}
		slots = make(chan struct{}, knocking)
	)
	for _, n := range nets {
		for _, h := range n.hosts() {
			if !Allowed(h.String()) {
				continue
			}
			for _, p := range ports {
				slots <- struct{}{}
				wg.Add(1)
				go func() {
					defer func() { <-slots; wg.Done() }()
					c, err := knock(ctx, "tcp4", net.JoinHostPort(h.String(), strconv.Itoa(p)))
					if err != nil {
						return
					}
					c.Close()
					mu.Lock()
					defer mu.Unlock()
					if found[h] == nil {
						found[h] = map[int]bool{}
					}
					found[h][p] = true
				}()
			}
		}
	}
	wg.Wait()
	return found
}
