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
	// The knocks begin this many at a time, knockPause apart: those of a whole batch, four for
	// each address, in 0.8 s
	knockBurst = 8
	knockPause = 3 * time.Millisecond
)

// knockFor is how long after a batch's first knock its last one begins at the latest, when
// another batch follows: the system has then forgotten the addresses nobody has before that
// one starts (see batchEvery). The requests of a sweep take as long.
var knockFor = time.Second

// knock connects to a port; tests replace it.
var knock = netdial.Dialer{Timeout: knockWait}.DialContext

// openPorts are which of ports each device on nets has open, by its address. It asks the same
// addresses as a sweep that starts with it, at about the same time: see askedAtOnce.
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
	for b, batch := range all {
		begin := start.Add(time.Duration(b) * batchEvery)
		if sleep(ctx, time.Until(begin)) != nil {
			break
		}
		begun := 0
		for _, p := range ports {
			for _, t := range batch {
				if ctx.Err() != nil {
					return found
				}
				if !Allowed(t.addr.String()) {
					continue
				}
				if begun++; begun%knockBurst == 0 && sleep(ctx, knockPause) != nil {
					break
				}
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return found
				}
				if len(all) > 1 && time.Since(begin) > knockFor {
					<-slots
					break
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

// knocksAtOnce is how many connections may be tried at a time: those of a whole batch, or as
// many as the files this program may have open leave, with room for the sweeps' sockets. With
// few, a batch that another follows may end before every port was tried.
func knocksAtOnce() int {
	var l syscall.Rlimit
	most := 4 * askedAtOnce
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &l) != nil || l.Cur > uint64(most+256) {
		return most
	}
	return max(32, int(l.Cur)-256)
}
