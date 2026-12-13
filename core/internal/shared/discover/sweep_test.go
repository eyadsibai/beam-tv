package discover

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"reflect"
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
		{"eth0", up, "10.1.2.3/22", "10.1.2.3 10.1.0.0/22 10.1.0.0/22"}, // 1024 addresses: all of them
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
	// discover.py's SKIP_IFACES, macOS's among them
	for _, name := range strings.Fields("docker0 br-1a2b veth9 virbr0 tailscale0 wg0 tun0 ztabc utun3 awdl0 llw0 gif0 stf0 anpi0 ap1") {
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
	n := Network{Own: netip.MustParseAddr("192.168.8.2"), Search: netip.MustParsePrefix("192.168.8.0/29")}
	var got []string
	for _, h := range n.hosts() {
		got = append(got, strings.TrimPrefix(h.String(), "192.168.8."))
	}
	if g := strings.Join(got, " "); g != "1 3 4 5 6" {
		t.Error(g)
	}
	top := Network{Own: netip.MustParseAddr("10.255.255.254"), Search: netip.MustParsePrefix("10.255.252.0/22")}
	if n := len(top.hosts()); n != 1021 {
		t.Error(n)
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

// An answer is taken only from an address on the network.
func TestAnAnswerFromElsewhere(t *testing.T) {
	n := loopbackNet(t)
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
	was := mdnsSweep
	defer func() { mdnsSweep = was }()
	mdnsSweep = quick(port)
	answers, err := Browse(context.Background(), []Network{n}, CastService)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, a := range answers {
		count[a.From.String()]++
	}
	if want := map[string]int{"127.77.0.3": 1, "127.77.0.4": maxFrom}; !reflect.DeepEqual(count, want) {
		t.Errorf("%v", count)
	}
	if c := Casts(answers)[netip.MustParseAddr("127.77.0.3")]; c.Name != "Den TV" || !c.Video {
		t.Errorf("%+v", c)
	}
	all := maxAnswers
	defer func() { maxAnswers = all }()
	maxAnswers = 4
	if answers, err := Browse(context.Background(), []Network{n}, CastService); len(answers) != 4 || err != nil {
		t.Errorf("%d answers, %v", len(answers), err)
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
	if answers, err := Browse(context.Background(), []Network{n}); answers != nil || err != nil {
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
