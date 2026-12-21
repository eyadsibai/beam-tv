package dlna

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// Searches for several TVs at once all have the port the firewall lets replies in to.
func TestSearchesShareThePort(t *testing.T) {
	free, err := net.ListenUDP("udp4", nil)
	if err != nil {
		t.Fatal(err)
	}
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	hosts := []string{"127.0.0.2", "127.0.0.3", "127.0.0.4"}
	from := make(chan int, len(hosts))
	var tvs []*net.UDPConn
	for _, host := range hosts {
		tv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(host), Port: 1900})
		if err != nil {
			t.Skip("can't stand in for a TV here: ", err)
		}
		defer tv.Close()
		tvs = append(tvs, tv)
		go func() {
			b := make([]byte, 2000)
			if _, src, err := tv.ReadFromUDP(b); err == nil {
				from <- src.Port
				tv.WriteToUDP([]byte("hello from "+host), src)
			}
		}()
	}
	said := make(chan string, len(hosts))
	for _, host := range hosts {
		go func() {
			raw, err := search(context.Background(), host, "x", port, map[string]bool{host: true})
			if err != nil {
				t.Error(err)
			}
			if string(raw) != "hello from "+host {
				t.Errorf("%s said %q", host, raw)
			}
			said <- string(raw)
		}()
	}
	for range hosts {
		<-said
		if got := <-from; got != port {
			t.Errorf("a search came from port %d, not %d", got, port)
		}
	}
	// One that's given up doesn't ask
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := search(ctx, hosts[0], "x", port, map[string]bool{hosts[0]: true}); err != context.Canceled {
		t.Error(err)
	}
	// What it sent would be here already: a loopback send is delivered as it's made. The port
	// is held a moment only, as other packages' tests may want 1900 on every address.
	tvs[0].SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	if _, _, err := tvs[0].ReadFromUDP(make([]byte, 2000)); err == nil {
		t.Error("a search that had given up asked the TV")
	}
}

// A TV that doesn't answer doesn't hold up the others: Play would reach them seconds apart.
func TestASilentTVDoesntHoldUpTheOthers(t *testing.T) {
	free, err := net.ListenUDP("udp4", nil)
	if err != nil {
		t.Fatal(err)
	}
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	silent, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.6"), Port: 1900})
	if err != nil {
		t.Skip("can't stand in for a TV here: ", err)
	}
	defer silent.Close()
	tv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.7"), Port: 1900})
	if err != nil {
		t.Skip("can't stand in for a TV here: ", err)
	}
	defer tv.Close()
	got := make(chan bool, 1)
	go func() {
		b := make([]byte, 2000)
		_, src, err := tv.ReadFromUDP(b)
		if err == nil {
			got <- true
			tv.WriteToUDP([]byte("ST: x\r\n"), src)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gone := make(chan error, 1)
	go func() {
		_, err := search(ctx, "127.0.0.6", "x", port, map[string]bool{"127.0.0.6": true})
		gone <- err
	}()
	b := make([]byte, 2000)
	silent.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := silent.ReadFromUDP(b); err != nil { // its search is out, and waiting
		t.Fatal("the silent TV wasn't asked: ", err)
	}
	start := time.Now()
	raw, err := search(context.Background(), "127.0.0.7", "x", port, map[string]bool{"127.0.0.7": true})
	if err != nil || string(raw) != "ST: x\r\n" {
		t.Fatalf("%q, %v", raw, err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("the TV that answers was found %v after asking: it waited for the silent one", took)
	}
	cancel()
	if err := <-gone; err != context.Canceled {
		t.Error(err)
	}
}

// A name looked up when the search's time is up says so in words, and is still
// the deadline for errors.Is: the caster tells a renderer that wasn't there yet
// from one that answered wrong by it (#625).
func TestALookupCutShortIsStillTheDeadline(t *testing.T) {
	for _, cut := range []func() (context.Context, context.CancelFunc){
		func() (context.Context, context.CancelFunc) { return context.WithTimeout(context.Background(), 0) },
		func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		},
	} {
		ctx, cancel := cut()
		_, err := search(ctx, "tv.invalid", "x", 0, map[string]bool{})
		cancel()
		if err == nil || !strings.HasPrefix(err.Error(), "can't find tv.invalid: ") || !errors.Is(err, ctx.Err()) {
			t.Errorf("a lookup cut short: %v, want it worded and still %v", err, ctx.Err())
		}
	}
}

// When another program had the port as the first search began, the searches share a random one.
// One that begins once the port is free again tries it again, and has it; the searches already
// under way keep theirs, and get their replies there (#610, #625).
func TestASearchTriesThePortAgain(t *testing.T) {
	taken, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := taken.LocalAddr().(*net.UDPAddr).Port
	tv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	at := func(c *net.UDPConn) int { return c.LocalAddr().(*net.UDPAddr).Port }
	early := &asking{addrs: map[string]bool{"127.0.0.1": true}, st: "x", got: make(chan []byte, 1)}
	first, doneFirst, err := share(port, early)
	if err != nil || at(first) == port {
		t.Fatalf("with the port taken: %v, port %d", err, at(first))
	}
	taken.Close()
	late := &asking{addrs: map[string]bool{"127.0.0.1": true}, st: "x", got: make(chan []byte, 1)}
	second, doneSecond, err := share(port, late)
	if err != nil || at(second) != port {
		t.Fatalf("once the port is free: %v, port %d, want %d", err, at(second), port)
	}
	third, doneThird, err := share(port, &asking{got: make(chan []byte, 1)})
	if err != nil || third != second {
		t.Errorf("a search while one is on the port doesn't share its socket: %v", err)
	}
	doneThird()
	if _, err := tv.WriteToUDP([]byte("to the early one"), first.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-early.got:
		if string(got) != "to the early one" {
			t.Errorf("the early search heard %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("the early search's reply didn't come on its random port")
	}
	doneFirst()
	if _, err := first.WriteToUDP([]byte("x"), tv.LocalAddr().(*net.UDPAddr)); err == nil {
		t.Error("the random port is still open once its last search is done")
	}
	repliesMu.Lock()
	still := sockets[port] == nil
	repliesMu.Unlock()
	if still {
		t.Error("the early search's end let go of the late one's socket")
	}
	doneSecond()
	repliesMu.Lock()
	left := len(sockets)
	repliesMu.Unlock()
	if left != 0 {
		t.Errorf("%d sockets left after the last search", left)
	}
}

// flaky is a socket whose reads fail, as an unconnected UDP socket's can over and over, then
// gives a reply, then is closed.
type flaky struct {
	mu     sync.Mutex
	reads  int
	failed int // the reads that fail before the reply
	closed chan struct{}
}

func (f *flaky) ReadFromUDP(b []byte) (int, *net.UDPAddr, error) {
	f.mu.Lock()
	f.reads++
	n, failed := f.reads, f.failed
	f.mu.Unlock()
	switch {
	case n <= failed:
		return 0, nil, errors.New("connection refused")
	case n == failed+1:
		return copy(b, "a reply"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2), Port: 1900}, nil
	}
	<-f.closed
	return 0, nil, net.ErrClosed
}

// A read error that keeps coming back doesn't have the loop spin: it backs off, and a reply
// after it still gets to its search (#610, #625).
func TestRepliesBackOffAnErrorThatKeepsComing(t *testing.T) {
	f := &flaky{failed: 1 << 30, closed: make(chan struct{})}
	r := &replies{waiting: map[*asking]struct{}{}}
	ended := make(chan struct{})
	go func() { r.read(f); close(ended) }()
	a := &asking{addrs: map[string]bool{"127.0.0.2": true}, st: "x", got: make(chan []byte, 1)}
	repliesMu.Lock()
	r.waiting[a] = struct{}{}
	repliesMu.Unlock()
	time.Sleep(300 * time.Millisecond)
	f.mu.Lock()
	reads := f.reads
	f.failed = reads // the next read is the reply
	f.mu.Unlock()
	if reads > 30 {
		t.Errorf("%d reads in 300 ms of errors", reads)
	}
	select {
	case got := <-a.got:
		if string(got) != "a reply" {
			t.Errorf("heard %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("the reply after the errors didn't come")
	}
	close(f.closed)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the loop didn't end with its socket")
	}
}
