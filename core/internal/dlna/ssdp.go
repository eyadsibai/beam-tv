package dlna

import (
	"errors"
	"net"
	"strings"
	"sync"
	"time"
)

// replies is the UDP socket the searches share while any runs: the port is the one the
// firewall lets replies in to, and each reply goes to the search that asked that address. A
// TV that's off doesn't hold up the others' searches then, nor Play on them in a broadcast.
type replies struct {
	conn    *net.UDPConn
	users   int
	waiting map[*asking]struct{}
}

// asking is a search waiting for its TV's reply.
type asking struct {
	addrs map[string]bool
	st    string
	got   chan []byte
}

var (
	repliesMu sync.Mutex
	sockets   = map[int]*replies{} // by the port asked for
)

// share gives the socket for port, opening it for the first search, and registers a for its
// replies. It falls back to a random port when another program has that one, as a search on
// its own did; a search that begins while the shared socket is on a random one tries the port
// again, and the searches after it share the port once it has it. Those already under way keep
// their socket till they're done.
func share(port int, a *asking) (*net.UDPConn, func(), error) {
	repliesMu.Lock()
	defer repliesMu.Unlock()
	r := sockets[port]
	if r == nil || !r.on(port) {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
		switch {
		case err == nil:
		case r != nil: // still taken: share the random one
		default: // in use (e.g. another dlna run); a random port works when the firewall allows it
			if conn, err = net.ListenUDP("udp4", nil); err != nil {
				return nil, nil, err
			}
		}
		if conn != nil {
			r = &replies{conn: conn, waiting: map[*asking]struct{}{}}
			sockets[port] = r
			go r.read(conn)
		}
	}
	r.users++
	r.waiting[a] = struct{}{}
	return r.conn, func() {
		repliesMu.Lock()
		defer repliesMu.Unlock()
		delete(r.waiting, a)
		if r.users--; r.users == 0 {
			r.conn.Close()
			if sockets[port] == r {
				delete(sockets, port)
			}
		}
	}, nil
}

// on is whether its socket is on port (any is, for 0).
func (r *replies) on(port int) bool {
	return port == 0 || r.conn.LocalAddr().(*net.UDPAddr).Port == port
}

// datagrams is what read reads: the socket, but for the tests.
type datagrams interface {
	ReadFromUDP(b []byte) (int, *net.UDPAddr, error)
}

// readBackoff is how long read waits after a failed read, at first and at most: an error that
// keeps coming back mustn't have it spin.
var readBackoff = [2]time.Duration{5 * time.Millisecond, 500 * time.Millisecond}

// read hands each reply to the searches that asked its sender, until the socket is closed.
// Anything else on the LAN can send to this port: only a TV's reply counts.
func (r *replies) read(c datagrams) {
	buf := make([]byte, 4096)
	wait := time.Duration(0)
	for {
		n, src, err := c.ReadFromUDP(buf)
		if errors.Is(err, net.ErrClosed) {
			return // the last search is done
		}
		if err != nil { // e.g. an ICMP error from an earlier send: the others' replies still come
			wait = min(max(2*wait, readBackoff[0]), readBackoff[1])
			time.Sleep(wait)
			continue
		}
		wait = 0
		reply := append([]byte(nil), buf[:n]...)
		repliesMu.Lock()
		var from, named []*asking
		for a := range r.waiting {
			if a.addrs[src.IP.String()] {
				from = append(from, a)
				if saysST(reply, a.st) {
					named = append(named, a)
				}
			}
		}
		if len(named) > 0 { // two searches of one TV: each gets the reply for its own service
			from = named
		}
		for _, a := range from {
			select {
			case a.got <- reply:
			default: // it has its reply already
			}
		}
		repliesMu.Unlock()
	}
}

// saysST tells whether an SSDP reply names st on its ST line.
func saysST(reply []byte, st string) bool {
	for line := range strings.SplitSeq(string(reply), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "st") && strings.TrimSpace(v) == st {
			return true
		}
	}
	return false
}
