//go:build linux || darwin

package contract

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// FreePort is a port that's free on 127.0.0.1 just now, for TCP and UDP. Another program can
// take it before the test's own does: use it only for what doesn't listen as it starts (a
// DLNA_PORT, say), and WebOnFreePort for what does.
func FreePort(t testing.TB) int {
	t.Helper()
	for range 20 {
		_, port, _ := net.SplitHostPort(freeAddress(t, "127.0.0.1"))
		if n, _ := strconv.Atoi(port); portsFree("127.0.0.1", []int{n}) {
			return n
		}
	}
	t.Fatal("127.0.0.1 has no port that's free for TCP and UDP")
	return 0
}

// freeAddress is host with a port that's free there just now, for TCP.
func freeAddress(t testing.TB, host string) string {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// WebOnFreePort runs `rimokon web`, as start does it, on a free port of host's, and waits until
// it listens there: it's the program and its address. Another program can take the port
// meanwhile: when web says so, it's started again on another one, a few times. Any other end is
// the test's failure.
func (h *Home) WebOnFreePort(host string, start func(port string) *Process) (*Process, string) {
	h.t.Helper()
	const tries = 5
	var taken []string
	for range tries {
		address := freeAddress(h.t, host)
		_, port, _ := net.SplitHostPort(address)
		p := start(port)
		// What it says, and not whether anyone answers there: that could be the other program
		another := func() bool { return strings.Contains(p.Out(), " web is already running") }
		listens := func() bool { return strings.Contains(p.Out(), ":"+port+"/?t=") && !another() }
		h.Within(30*time.Second, "web to listen on "+address, func() bool { return p.Ended() || listens() })
		if listens() {
			return p, address
		}
		r := p.Wait()
		if !another() && !strings.Contains(r.Err, ":"+port+" (Address already in use)") {
			h.t.Fatalf("web ended with exit code %d before it listened on %s: %q", r.Code, address, r.Err)
		}
		taken = append(taken, address)
	}
	h.t.Fatalf("other programs took %d free ports before web listened on them: %s", tries, strings.Join(taken, ", "))
	return nil, ""
}
