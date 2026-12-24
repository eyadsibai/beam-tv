package discover

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestNetworksOf(t *testing.T) {
	ip := func(s string) net.Addr {
		a, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		return &net.IPNet{IP: a, Mask: n.Mask}
	}
	const up = net.FlagUp | net.FlagBroadcast | net.FlagMulticast
	for _, c := range []struct {
		name  string
		flags net.Flags
		addrs string
		want  string // own, link and search of each
	}{
		{"wlan0", up, "192.168.8.5/24", "192.168.8.5 192.168.8.0/24 192.168.8.0/24"},
		{"eth0", up, "10.1.2.3/22", "10.1.2.3 10.1.0.0/22 10.1.0.0/22"}, // preserve the complete /22
		{"eth0", up, "10.1.2.3/21", "10.1.2.3 10.1.0.0/21 10.1.2.0/24"}, // more: those around its own
		{"eth0", up, "172.31.255.9/12", "172.31.255.9 172.16.0.0/12 172.31.255.0/24"},
		{"eth0", up, "169.254.7.7/16", "169.254.7.7 169.254.0.0/16 169.254.7.0/24"},
		{"eth0", up, "192.0.2.1/27", "192.0.2.1 192.0.2.0/27 192.0.2.0/27"}, // the tests' own
		{"eth0", up, "192.168.8.1/30", "192.168.8.1 192.168.8.0/30 192.168.8.0/30"},
		{"eth0", up, "192.168.8.1/31", ""},
		{"eth0", up, "192.168.8.1/32", ""},
		{"eth0", up, "fe80::1/64", ""},
		{"eth0", up, "fd00::1/64 192.168.8.5/24", "192.168.8.5 192.168.8.0/24 192.168.8.0/24"},
		{"eth0", up, "192.168.8.5/25 10.0.0.5/24", "192.168.8.5 192.168.8.0/25 192.168.8.0/25; 10.0.0.5 10.0.0.0/24 10.0.0.0/24"},
		// Not private, or not all of it
		{"eth0", up, "203.0.113.5/24", ""},
		{"eth0", up, "100.64.0.5/24", ""}, // Tailscale's and carriers' range
		{"eth0", up, "198.18.0.5/24", ""},
		{"eth0", up, "172.32.0.5/24", ""},
		{"eth0", up, "192.168.8.5/15", ""},
		{"eth0", up, "10.0.0.5/7", ""},
		{"eth0", up, "127.0.0.1/8", ""},
		{"eth0", up, "0.0.0.0/0", ""},
		// Down, loopback, or a VPN's
		{"eth0", net.FlagBroadcast, "192.168.8.5/24", ""},
		{"lo", up | net.FlagLoopback, "192.168.8.5/24", ""},
		{"proton0", up | net.FlagPointToPoint, "10.2.0.2/24", ""},
	} {
		var addrs []net.Addr
		for _, a := range strings.Fields(c.addrs) {
			addrs = append(addrs, ip(a))
		}
		var got []string
		for _, n := range networksOf(c.name, c.flags, addrs) {
			got = append(got, n.Own.String()+" "+n.Link.String()+" "+n.Search.String())
		}
		if g := strings.Join(got, "; "); g != c.want {
			t.Errorf("%s %v %s: %q, want %q", c.name, c.flags, c.addrs, g, c.want)
		}
	}
	// discover.py's SKIP_IFACES, as they were, macOS's among them
	for _, name := range strings.Fields("docker0 br-1a2b veth9 virbr0 podman0 cni-pod lxcbr0 vmnet8 vboxnet0 tailscale0 wg0 tun0 ztabc utun3 awdl0 llw0 gif0 stf0 anpi0 ap1") {
		if n := networksOf(name, up, []net.Addr{ip("192.168.8.5/24")}); n != nil {
			t.Errorf("%s is searched", name)
		}
	}
}

// TestNetworksHere reads this computer's own interfaces, and asks nobody anything: macOS's are
// another system's than Linux's.
func TestNetworksHere(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	nets, err := Networks()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nets {
		if !n.Link.Contains(n.Own) || !n.Link.Contains(n.Search.Addr()) || n.Own.IsLoopback() || n.Search.Bits() < 22 {
			t.Errorf("%+v", n)
		}
	}
}

func TestNetworksWhenOff(t *testing.T) {
	if n, err := Networks(); n != nil || err != nil {
		t.Error(n, err)
	}
}

func TestHosts(t *testing.T) {
	n := network("192.168.8.2", "192.168.8.0/29")
	var got []string
	for _, h := range n.hosts() {
		got = append(got, strings.TrimPrefix(h.String(), "192.168.8."))
	}
	if g := strings.Join(got, " "); g != "1 3 4 5 6" {
		t.Error(g)
	}
	top := network("10.255.255.254", "10.255.252.0/22")
	if n := len(top.hosts()); n != 1021 {
		t.Error(n)
	}
}

func TestNetworksNotToSearch(t *testing.T) {
	own := netip.MustParseAddr("127.0.0.1")
	for _, p := range []string{"127.0.0.0/8", "127.0.0.0/21", "fd00::/120", "::ffff:127.0.0.0/120"} {
		link := netip.MustParsePrefix(p)
		for _, n := range []Network{{Own: own, Link: link, Search: link}, {Own: netip.MustParseAddr("fd00::1"), Link: link, Search: link}, {}} {
			if err := quick(9, "a").run(context.Background(), []Network{n}, nil); !errors.Is(err, errNetwork) {
				t.Errorf("%v: %v", n, err)
			}
			if b, _ := batches([]Network{n}); len(b) != 0 {
				t.Errorf("%v: %d batches", n, len(b))
			}
		}
	}
}

// At is one address, from this computer's networks it's on, or by the way there.
func TestAt(t *testing.T) {
	lan, wifi := network("192.168.8.2", "192.168.8.0/24"), network("192.168.8.3", "192.168.8.0/24")
	nets := []Network{lan, network("10.0.0.2", "10.0.0.0/24"), wifi}
	for _, c := range []struct {
		addr, source string
		own          []string
		far          bool
	}{
		{"192.168.8.9", "", []string{"192.168.8.2", "192.168.8.3"}, false},
		{"192.168.8.255", "192.168.8.2", nil, false}, // everybody on it
		{"192.168.8.0", "192.168.8.2", nil, false},
		{"192.168.9.255", "10.0.0.2", []string{"10.0.0.2"}, true}, // which may be a device's, behind a router
		{"192.168.9.9", "10.0.0.2", []string{"10.0.0.2"}, true},
		{"192.168.9.9", "", nil, false},            // no way there
		{"192.168.9.9", "192.168.9.9", nil, false}, // on an interface that isn't searched
		{"192.168.8.2", "192.168.8.2", nil, false},
		{"8.8.8.8", "10.0.0.2", nil, false},
		{"203.0.113.9", "10.0.0.2", nil, false}, // TEST-NET-3: public, as no LAN has it
		{"127.0.0.1", "127.0.0.1", nil, false},
		{"fd00::9", "10.0.0.2", nil, false},
	} {
		got := at(netip.MustParseAddr(c.addr), nets, func(netip.Addr) netip.Addr {
			a, _ := netip.ParseAddr(c.source)
			return a
		})
		var own []string
		for _, n := range got {
			own = append(own, n.Own.String())
			if h := n.hosts(); len(h) != 1 || h[0].String() != c.addr || n.Link.Bits() != 32 || n.far != c.far || n.check() != nil {
				t.Errorf("%s: %+v asks %v", c.addr, n, h)
			}
		}
		if !reflect.DeepEqual(own, c.own) {
			t.Errorf("%s: from %v", c.addr, own)
		}
	}
	if n, err := At(netip.MustParseAddr("192.168.8.9")); n != nil || err != nil { // Off
		t.Error(n, err)
	}
	for _, a := range []string{"127.0.0.1", "127.77.0.9"} { // which loopback isn't
		n, err := At(netip.MustParseAddr(a))
		if all, left := batches(n); err != nil || len(n) != 1 || !n[0].far || left != 0 || len(all) != 1 || len(all[0]) != 1 || all[0][0].addr.String() != a {
			t.Error(a, n, all, err)
		}
	}
}

func network(own, link string) Network {
	p := netip.MustParsePrefix(link)
	return Network{Own: netip.MustParseAddr(own), Link: p, Search: p}
}

func TestOutside(t *testing.T) {
	large := func(own, link, search string) Network {
		return Network{Own: netip.MustParseAddr(own), Link: netip.MustParsePrefix(link), Search: netip.MustParsePrefix(search)}
	}
	home := network("192.168.8.2", "192.168.8.0/24")
	a := large("10.1.2.3", "10.1.0.0/21", "10.1.2.0/24")
	for _, c := range []struct {
		nets []Network
		want int
	}{
		{nil, 0},
		{[]Network{home, network("10.1.0.9", "10.1.0.0/22")}, 0},
		{[]Network{a, home}, 2046 - 254},
		{[]Network{a, large("10.1.2.4", "10.1.0.0/21", "10.1.2.0/24")}, 2046 - 254},   // cable and Wi-Fi
		{[]Network{a, large("10.1.3.4", "10.1.0.0/21", "10.1.3.0/24")}, 2046 - 2*254}, // in another part of it
		{[]Network{a, large("172.16.0.5", "172.16.0.0/20", "172.16.0.0/24")}, 2046 - 254 + 4094 - 254},
		{[]Network{large("172.31.255.9", "172.16.0.0/12", "172.31.255.0/24")}, 1<<20 - 2 - 254},
		{[]Network{{Own: a.Own, Link: netip.MustParsePrefix("10.1.2.9/32"), Search: netip.MustParsePrefix("10.1.2.9/32")}, {}}, 0}, // At
	} {
		if got := outside(c.nets); got != c.want {
			t.Errorf("%+v: %d, not %d", c.nets, got, c.want)
		}
	}
}

func TestBatches(t *testing.T) {
	small, large := network("192.168.8.2", "192.168.8.0/24"), network("10.1.0.9", "10.1.0.0/22")
	count := func(start int, nets ...Network) (sizes []int, asked map[netip.Addr]int, left int) {
		nets = slices.Clone(nets)
		for i := range nets {
			nets[i].start = start
		}
		asked = map[netip.Addr]int{}
		all, left := batches(nets)
		for _, b := range all {
			sizes = append(sizes, len(b))
			for _, t := range b {
				asked[t.addr]++
			}
		}
		return sizes, asked, left
	}
	for _, c := range []struct {
		nets  []Network
		sizes []int
		left  int
	}{
		{nil, nil, 0},
		{[]Network{small}, []int{253}, 0},
		{[]Network{large}, []int{512, 509}, 0},
		{[]Network{small, large}, []int{512, 512}, 250},
		{[]Network{small, network("192.168.8.3", "192.168.8.0/24")}, []int{252}, 0}, // two interfaces on one
	} {
		for _, start := range []int{0, 200, 1023} {
			sizes, asked, left := count(start, c.nets...)
			if !reflect.DeepEqual(sizes, c.sizes) || left != c.left {
				t.Errorf("%v from %d: %v and %d left", c.nets, start, sizes, left)
			}
			for a, n := range asked {
				if n != 1 || a == small.Own || a == large.Own {
					t.Errorf("%v: %v %d times", c.nets, a, n)
				}
			}
		}
	}
	// Of more than two batches hold, another start leaves out others
	_, one, _ := count(0, small, large)
	for _, start := range []int{256, 512, 768, 1023} {
		_, next, _ := count(start, small, large)
		for a := range next {
			one[a]++
		}
	}
	if len(one) != 253+1021 {
		t.Errorf("only %d ever asked", len(one))
	}
}

// No more than askedAtOnce new addresses in any 3 s: a batch's last round is over 3 s before
// the next one.
func TestBatchesAreFarEnoughApart(t *testing.T) {
	for _, s := range []sweep{mdnsSweep, ssdpSweep} {
		if last := time.Duration(s.rounds-1)*s.every + sweepRetry; batchEvery < last+3*time.Second {
			t.Errorf("%v: a batch every %v, whose last round ends after %v", s.group, batchEvery, last)
		}
	}
}

// Each round has every address of the batch, and starts with another; an address on two
// networks is asked from each in turn.
func TestRounds(t *testing.T) {
	nets := []Network{network("192.168.8.2", "192.168.8.0/28"), network("192.168.8.3", "192.168.8.0/28"), network("10.0.0.1", "10.0.0.0/29")}
	all, _ := batches(nets)
	batch := all[0]
	from := map[netip.Addr]map[int]int{}
	for r := range 3 {
		ask := round(batch, len(nets), r, 3)
		for n, hosts := range ask {
			for _, h := range hosts {
				if from[h] == nil {
					from[h] = map[int]int{}
				}
				from[h][n]++
			}
		}
	}
	all, _ = batches(nets[:1])
	firsts, one := map[netip.Addr]bool{}, all[0]
	for r := range 3 {
		firsts[round(one, 1, r, 3)[0][0]] = true
	}
	if len(firsts) != 3 {
		t.Errorf("rounds start with %v", firsts)
	}
	for a, n := range from {
		want := map[int]int{0: 2, 1: 1}
		if nets[2].Link.Contains(a) {
			want = map[int]int{2: 3}
		}
		if !reflect.DeepEqual(n, want) {
			t.Errorf("%v: %v", a, n)
		}
	}
	if len(from) != 12+5 {
		t.Error(len(from))
	}
}

// In any 3 s Linux is asked to find only so many addresses. Here that's 2, and 200 ms.
func TestTheNextBatchWaits(t *testing.T) {
	n := loopbackNet(t)
	defer func(at int, every time.Duration) { askedAtOnce, batchEvery = at, every }(askedAtOnce, batchEvery)
	askedAtOnce, batchEvery = 2, 200*time.Millisecond
	var mu sync.Mutex
	first, times, port := map[string]time.Time{}, map[string]int{}, 0
	for _, ip := range []string{"127.77.0.2", "127.77.0.3", "127.77.0.4", "127.77.0.5", "127.77.0.6"} {
		port = device(t, ip, port, func(int, []byte) []string {
			mu.Lock()
			defer mu.Unlock()
			if times[ip]++; times[ip] == 1 {
				first[ip] = time.Now()
			}
			return []string{"!"}
		})
	}
	heard := map[netip.Addr]int{}
	start := time.Now()
	if err := quick(port, "a").run(context.Background(), []Network{n}, func(a netip.Addr, _ []byte) { heard[a]++ }); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 560*time.Millisecond { // the second batch, its last round, and the wait
		t.Error("it ended after", d)
	}
	mu.Lock()
	defer mu.Unlock()
	early := 0
	for ip, at := range first {
		if times[ip] != 3 {
			t.Errorf("%s was asked %d times", ip, times[ip])
		}
		if at.Sub(start) < batchEvery {
			early++
		}
	}
	if len(first) != maxBatches*askedAtOnce || early != askedAtOnce || len(heard) != len(first) {
		t.Errorf("%d asked, %d of them at once, %d heard", len(first), early, len(heard))
	}
}

// A socket sends only so many requests, however many are for each address, and they go out
// with pauses.
func TestWhatOneSocketSends(t *testing.T) {
	loopbackNet(t)
	n := network("127.77.1.1", "127.77.1.0/26")
	var mu sync.Mutex
	var first, last time.Time
	sent, port := map[int]int{}, 0
	for i := 2; i < 63; i++ {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 77, 1, byte(i)), Port: port})
		if err != nil {
			t.Fatal(err)
		}
		port = c.LocalAddr().(*net.UDPAddr).Port
		done := make(chan struct{})
		go func() {
			defer close(done)
			for buf := make([]byte, 9); ; {
				_, from, err := c.ReadFromUDP(buf)
				if err != nil {
					return
				}
				mu.Lock()
				if last = time.Now(); first.IsZero() {
					first = last
				}
				sent[from.Port]++
				mu.Unlock()
			}
		}()
		t.Cleanup(func() { c.Close(); <-done })
	}
	s := quick(port, "a", "b", "c", "d")
	s.rounds = 1
	if err := s.run(context.Background(), []Network{n}, nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	all := 0
	for _, n := range sent {
		all += n
		if n > socketHolds {
			t.Errorf("%d from one socket", n)
		}
	}
	if all != 4*61 {
		t.Errorf("%d sent", all)
	}
	if d := last.Sub(first); d < 20*time.Millisecond {
		t.Error("all sent within", d)
	}
	// A round that takes too long (28 ms at least, here) stops where it is
	defer func(was time.Duration) { sweepRetry = was }(sweepRetry)
	sweepRetry = 10 * time.Millisecond
	clear(sent)
	mu.Unlock()
	err := s.run(context.Background(), []Network{n}, nil)
	mu.Lock()
	if all = 0; err != nil {
		t.Fatal(err)
	}
	for _, n := range sent {
		all += n
	}
	if all == 4*61 {
		t.Error("the round went on past its end")
	}
}

// loopbackNet is a network of 127.77.0.1 (this computer) to 127.77.0.6, on loopback.
func loopbackNet(t *testing.T) Network {
	own, link := netip.MustParseAddr("127.77.0.1"), netip.MustParsePrefix("127.77.0.0/29")
	if c, err := net.ListenPacket("udp4", "127.77.0.1:0"); err != nil {
		t.Skip("only 127.0.0.1 here:", err) // macOS
	} else {
		c.Close()
	}
	return Network{Own: own, Link: link, Search: link}
}

// device hears what's sent to ip:port, and answers each request with what reply gives.
func device(t *testing.T, ip string, port int, reply func(n int, p []byte) []string) int {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(ip), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 2048)
		for i := 0; ; i++ {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			for _, r := range reply(i, buf[:n]) {
				c.WriteToUDP([]byte(r), from)
			}
		}
	}()
	t.Cleanup(func() { c.Close(); <-done })
	return c.LocalAddr().(*net.UDPAddr).Port
}

func quick(port int, packets ...string) sweep {
	s := sweep{group: netip.AddrPortFrom(mdnsSweep.group.Addr(), uint16(port)), ttl: 1, rounds: 3,
		every: 30 * time.Millisecond, wait: 300 * time.Millisecond}
	for _, p := range packets {
		s.packets = append(s.packets, []byte(p))
	}
	return s
}

func TestEveryAddressIsAskedEachRound(t *testing.T) {
	n := loopbackNet(t)
	var mu sync.Mutex
	asked, got := map[string]int{}, map[string]int{}
	hear := func(ip string) func(int, []byte) []string {
		return func(i int, p []byte) []string {
			mu.Lock()
			defer mu.Unlock()
			asked[ip+string(p)]++
			return []string{string(p) + "!"}
		}
	}
	port := device(t, "127.77.0.3", 0, hear("3"))
	device(t, "127.77.0.6", port, hear("6"))
	device(t, "127.77.0.1", port, hear("1")) // this computer itself
	device(t, "127.77.0.9", port, hear("9")) // not on the network
	err := quick(port, "a", "b").run(context.Background(), []Network{n}, func(from netip.Addr, data []byte) {
		got[from.String()+" "+string(data)]++
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := map[string]int{"3a": 3, "3b": 3, "6a": 3, "6b": 3}; !reflect.DeepEqual(asked, want) {
		t.Errorf("asked %v", asked)
	}
	if want := map[string]int{"127.77.0.3 a!": 3, "127.77.0.3 b!": 3, "127.77.0.6 a!": 3, "127.77.0.6 b!": 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestReadsTheFirstAnswerBeforeAskingAgain(t *testing.T) {
	n := loopbackNet(t)
	readFirst := make(chan struct{})
	readBeforeNext := make(chan bool, 1)
	port := device(t, "127.77.0.3", 0, func(i int, _ []byte) []string {
		switch i {
		case 0:
			return []string{"first"}
		case 1:
			select {
			case <-readFirst:
				readBeforeNext <- true
			default:
				readBeforeNext <- false
			}
		}
		return nil
	})
	s := quick(port, "ask")
	s.rounds, s.every, s.wait = 2, time.Second, time.Second
	var readOnce sync.Once
	if err := s.run(context.Background(), []Network{n}, func(_ netip.Addr, data []byte) {
		if string(data) == "first" {
			readOnce.Do(func() { close(readFirst) })
		}
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case before := <-readBeforeNext:
		if !before {
			t.Error("the second request arrived before the first answer was read")
		}
	default:
		t.Fatal("the device did not receive a second request")
	}
}

// An answer is taken only from an address on the network.
func TestAnAnswerFromElsewhere(t *testing.T) {
	n := loopbackNet(t)
	n.Search = netip.MustParsePrefix("127.77.0.0/30") // not all of it is asked address by address
	other, err := net.ListenPacket("udp4", "127.77.0.9:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	c, err := mdnsSweep.listen(context.Background(), n, 0)
	if err != nil {
		t.Fatal(err)
	}
	here, err := net.ListenPacket("udp4", "127.77.0.5:0")
	if err != nil {
		t.Fatal(err)
	}
	defer here.Close()
	other.WriteTo([]byte("elsewhere"), c.LocalAddr())
	here.WriteTo([]byte("here"), c.LocalAddr())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var mu sync.Mutex
	var got []string
	read(ctx, c, n, &mu, func(from netip.Addr, data []byte) {
		got = append(got, from.String()+" "+string(data))
		cancel()
	})
	if !reflect.DeepEqual(got, []string{"127.77.0.5 here"}) {
		t.Error(got)
	}
	if _, err := c.WriteTo([]byte("x"), here.LocalAddr()); !errors.Is(err, net.ErrClosed) {
		t.Error("the socket is still open:", err)
	}
}

// An error (an earlier request's, say) doesn't end the reading.
func TestReadGoesOnAfterAnError(t *testing.T) {
	n := loopbackNet(t)
	c, err := mdnsSweep.listen(context.Background(), n, 0)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Unix(1, 0))
	time.AfterFunc(50*time.Millisecond, func() {
		c.SetReadDeadline(time.Time{})
		c.WriteTo([]byte("late"), c.LocalAddr())
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var mu sync.Mutex
	got := ""
	read(ctx, c, n, &mu, func(_ netip.Addr, data []byte) {
		got = string(data)
		cancel()
	})
	if got != "late" {
		t.Errorf("%q", got)
	}
}

func TestAgainWhenTheresNoRoom(t *testing.T) {
	full, tries := os.NewSyscallError("sendto", syscall.ENOBUFS), 0
	try := func() error {
		if tries++; tries < 3 {
			return full
		}
		return nil
	}
	if err := again(context.Background(), time.Now().Add(time.Minute), try); err != nil || tries != 3 {
		t.Error(err, tries)
	}
	tries = -1000
	if err := again(context.Background(), time.Now().Add(30*time.Millisecond), try); err != full || tries > -990 {
		t.Error(err, tries)
	}
	tries = 0
	if err := again(context.Background(), time.Now().Add(time.Minute), func() error { tries++; return syscall.EPERM }); err != syscall.EPERM || tries != 1 {
		t.Error(err, tries)
	}
}

func TestBrowseDropsTheSameAnswerAgainAndLimitsADevice(t *testing.T) {
	n := loopbackNet(t)
	answer := func(name string) string {
		for _, a := range corpus(t) {
			if a.What == "a Chromecast" {
				return strings.Replace(string(a.data(t)), "Den TV", name, 1)
			}
		}
		t.Fatal("not in the corpus")
		return ""
	}
	one, many := answer("Den TV"), make([]string, maxFrom+5)
	for i := range many {
		many[i] = answer("Den" + string(rune('A'+i)) + "TV")
	}
	port := device(t, "127.77.0.3", 0, func(int, []byte) []string { return []string{"junk", one, one} })
	device(t, "127.77.0.4", port, func(int, []byte) []string { return many })
	// A speaker in more groups than an address may give answers
	var groups []string
	for i := range maxFrom + 1 {
		groups = append(groups, string(cast("g"+string(rune('a'+i)), 32187)))
	}
	device(t, "127.77.0.5", port, func(int, []byte) []string { return append(groups, one) })
	was := mdnsSweep
	defer func() { mdnsSweep = was }()
	mdnsSweep = quick(port)
	answers, unasked, err := Browse(context.Background(), []Network{n}, CastService)
	if unasked != 0 {
		t.Errorf("%d unasked", unasked)
	}
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, a := range answers {
		count[a.From.String()]++
	}
	if want := map[string]int{"127.77.0.3": 1, "127.77.0.4": maxFrom, "127.77.0.5": 1}; !reflect.DeepEqual(count, want) {
		t.Errorf("%v", count)
	}
	if c := Casts(answers)[netip.MustParseAddr("127.77.0.3")]; c.Name != "Den TV" || !c.Video {
		t.Errorf("%+v", c)
	}
	all := maxAnswers
	defer func() { maxAnswers = all }()
	maxAnswers = 2
	if answers, _, err := Browse(context.Background(), []Network{n}, CastService); len(answers) != 2 || err != nil {
		t.Errorf("%d answers, %v", len(answers), err)
	}
}

// Some addresses that say all they may don't keep out one that answers after them.
func TestManyAnswersFromAFewDontHideADevice(t *testing.T) {
	n := loopbackNet(t)
	defer func(s sweep, most, at int, every time.Duration) {
		mdnsSweep, maxAnswers, askedAtOnce, batchEvery = s, most, at, every
	}(mdnsSweep, maxAnswers, askedAtOnce, batchEvery)
	forger := func(from byte) func(int, []byte) []string {
		return func(int, []byte) (all []string) {
			for i := range byte(maxFrom) {
				all = append(all, string(cast(string([]byte{from, 'a' + i}), castPort)))
			}
			return all
		}
	}
	port := device(t, "127.77.0.4", 0, forger('x'))
	device(t, "127.77.0.5", port, forger('y'))
	device(t, "127.77.0.3", port, func(int, []byte) []string {
		time.Sleep(100 * time.Millisecond)
		return []string{string(cast("TV", castPort))}
	})
	mdnsSweep, maxAnswers = quick(port), 12
	answers, _, err := Browse(context.Background(), []Network{n}, CastService)
	if err != nil || Casts(answers)[netip.MustParseAddr("127.77.0.3")].Name != "TV" {
		t.Errorf("%+v, %v", answers, err)
	}
	askedAtOnce, batchEvery = 1, 100*time.Millisecond // two batches of it: of the five addresses, three are left
	if _, unasked, err := Browse(context.Background(), []Network{n}, CastService); unasked != 3 || err != nil {
		t.Error(unasked, err)
	}
}

func TestASweepEnds(t *testing.T) {
	n := loopbackNet(t)
	start := time.Now()
	if err := quick(9, "a").run(context.Background(), []Network{n}, nil); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d < 350*time.Millisecond || d > 3*time.Second { // 2 rounds later, and the wait
		t.Error(d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start = time.Now()
	long := quick(9, "a")
	long.wait = time.Minute
	if err := long.run(ctx, []Network{n}, nil); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Error("cancelled after", d)
	}
	if answers, _, err := Browse(context.Background(), []Network{n}); answers != nil || err != nil {
		t.Error("asked for nothing:", answers, err)
	}
}

// With BEAM_NO_DISCOVERY nothing leaves this machine, whatever networks it's given.
func TestOffSendsNothingPastLoopback(t *testing.T) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := send(context.Background(), c, []byte("x"), netip.MustParseAddrPort("192.0.2.7:5353"), time.Now()); !errors.Is(err, errOff) {
		t.Error(err)
	}
	away := netip.MustParsePrefix("192.0.2.0/30")
	nets := []Network{{Own: netip.MustParseAddr("192.0.2.1"), Link: away, Search: away}}
	if err := quick(9, "a").run(context.Background(), nets, nil); !errors.Is(err, errOff) {
		t.Error("a network's multicast:", err)
	}
}

func TestWhatASocketIsSetTo(t *testing.T) {
	n := loopbackNet(t)
	c, err := mdnsSweep.listen(context.Background(), n, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if a := c.LocalAddr().(*net.UDPAddr); a.IP.String() != "127.77.0.1" || a.Port == 0 || a.Port == 5353 {
		t.Error(a)
	}
	rc, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	rc.Control(func(fd uintptr) {
		if ttl, err := syscall.GetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_TTL); ttl != 1 || err != nil {
			t.Error("TTL", ttl, err)
		}
		if a, err := syscall.GetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF); a != n.Own.As4() || err != nil {
			t.Error("goes out by", a, err)
		}
	})
}

func TestNoRoom(t *testing.T) {
	for err, want := range map[error]bool{
		&net.OpError{Err: os.NewSyscallError("sendto", syscall.ENOBUFS)}: true,
		&net.OpError{Err: os.ErrDeadlineExceeded}:                        true,
		&net.OpError{Err: os.NewSyscallError("sendto", syscall.EPERM)}:   false,
		nil: false,
	} {
		if noRoom(err) != want {
			t.Error(err)
		}
	}
}

// When not even one socket can be had, or nothing can be sent anywhere, that's an error, not a network without devices.
func TestNoRequestSent(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0") // the address is nobody's here, so no socket can have it
	gone := Network{Own: netip.MustParseAddr("192.0.2.1"), Link: netip.MustParsePrefix("192.0.2.0/30"), Search: netip.MustParsePrefix("192.0.2.0/30")}
	if err := quick(9, "a").run(context.Background(), []Network{gone}, nil); err == nil {
		t.Error("no error")
	}
	if err := quick(9, "a").run(context.Background(), []Network{gone, loopbackNet(t)}, nil); err != nil {
		t.Error(err)
	}
}

// Networks only reads what this computer has: nothing is sent.
func TestEachSearchStartsElsewhere(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	starts := map[int]bool{}
	for range 20 {
		nets, err := Networks()
		if err != nil || len(nets) == 0 {
			t.Skip("on no network:", err)
		}
		for _, n := range nets {
			if n.start != nets[0].start {
				t.Error("one search, two places to start")
			}
		}
		starts[nets[0].start] = true
	}
	if len(starts) < 2 {
		t.Error("always from", starts)
	}
}

// A timer that wakes late, as a busy Mac's does, mustn't make a round longer and longer: there's
// only so much time for one, and the last addresses would be left out of it (#790). Here each
// pause ends 30 ms late, 63 of them, and the round has 1.5 s of the 1.9 that this would add up to.
func TestARoundKeepsToTheClock(t *testing.T) {
	loopbackNet(t)
	defer func(was func(context.Context, time.Duration) error, retry time.Duration) {
		sweepSleep, sweepRetry = was, retry
	}(sweepSleep, sweepRetry)
	sweepRetry = 1500 * time.Millisecond
	sweepSleep = func(ctx context.Context, d time.Duration) error {
		if d <= 0 {
			return ctx.Err()
		}
		return sleep(ctx, d+30*time.Millisecond)
	}
	// Every address of 127.0.0.0/8 is this computer's: one socket hears them all
	c, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadBuffer(1 << 20)
	heard := 0
	done := make(chan struct{})
	t.Cleanup(func() { c.Close(); <-done })
	go func() {
		defer close(done)
		for buf := make([]byte, 9); ; heard++ {
			if _, _, err := c.ReadFromUDP(buf); err != nil {
				return
			}
		}
	}()
	s := quick(c.LocalAddr().(*net.UDPAddr).Port, "a")
	s.rounds, s.wait = 1, 2*time.Second
	n := network("127.77.0.1", "127.77.0.0/23")
	n.far = true // no multicast: only what's sent to addresses counts
	if err := s.run(context.Background(), []Network{n}, nil); err != nil {
		t.Fatal(err)
	}
	c.Close()
	<-done
	if want := len(n.hosts()); heard != want || want < 500 {
		t.Errorf("%d of %d addresses were asked in the round", heard, want)
	}
}
