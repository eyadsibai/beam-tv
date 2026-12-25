package discover

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	drivers "github.com/eyadsibai/rimokon/core/internal/device"
)

// A receiver is one when it answers as one: its maker's name and an open port prove nothing. And one that may
// not be asked (the search is off) isn't.
func TestAReceiverIsAskedWhoItIs(t *testing.T) {
	var asked []netip.Addr
	answers := false
	drivers.RegisterSpeaker("test-receiver", drivers.SpeakerKind{Port: 99, ProbeMaker: func(maker string) bool { return maker == "testmaker" },
		Probe: func(_ context.Context, ip netip.Addr, _ int) bool { asked = append(asked, ip); return answers }})
	here, away := netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.0.2.9")
	is := func(ip netip.Addr, maker string) string {
		c := candidates{described: map[netip.Addr]description{ip: {maker: maker, name: "Den", plays: true}}}
		dev, _ := c.at(context.Background(), ip)
		return dev.Kind
	}
	if got := is(here, "TestMaker"); got != "dlna" || len(asked) != 1 {
		t.Errorf("one that doesn't answer: %s, asked %v", got, asked)
	}
	answers = true
	if got := is(here, "TestMaker"); got != "test-receiver" || len(asked) != 2 {
		t.Errorf("one that answers: %s, asked %v", got, asked)
	}
	if got := is(here, "Other"); got != "dlna" || len(asked) != 2 {
		t.Errorf("another maker's: %s, asked %v", got, asked)
	}
	if got := is(away, "TestMaker"); got != "dlna" || len(asked) != 2 {
		t.Errorf("with the search off: %s, asked %v", got, asked)
	}
}

// What an Android TV said its MAC is comes with it, and not with a device of another kind.
func TestTheMACAnAndroidTVSaidItHas(t *testing.T) {
	ip := netip.MustParseAddr("127.0.0.1")
	c := candidates{androids: map[netip.Addr]Android{ip: {Name: "Den", AdvertisedMAC: "02:00:00:00:00:09"}}}
	if dev, _ := c.at(context.Background(), ip); dev.Kind != "androidtv" || dev.Name != "Den" || dev.AdvertisedMAC != "02:00:00:00:00:09" {
		t.Errorf("%+v", dev)
	}
	c.said = map[netip.Addr]*heard{ip: {webOS: true}}
	if dev, _ := c.at(context.Background(), ip); dev.Kind != "lg" || dev.AdvertisedMAC != "" {
		t.Errorf("%+v", dev)
	}
}

// This computer's own media server isn't a device that answered; behind a router, its address is another's.
func TestThisComputerIsNoAnswer(t *testing.T) {
	n := network("192.0.2.1", "192.0.2.0/24")
	heardFrom := func(ips ...string) candidates {
		c := candidates{said: map[netip.Addr]*heard{}}
		for _, ip := range ips {
			c.said[netip.MustParseAddr(ip)] = &heard{}
		}
		return c
	}
	far := n
	far.far = true
	for _, c := range []struct {
		c    candidates
		n    Network
		want bool
	}{{heardFrom(), n, false}, {heardFrom("192.0.2.1"), n, false}, {heardFrom("192.0.2.1", "192.0.2.9"), n, true}, {heardFrom("192.0.2.1"), far, true}} {
		if got := c.c.others([]Network{c.n}); got != c.want {
			t.Errorf("%v, far %t: %t", c.c.addresses(), c.n.far, got)
		}
	}
}

// What Find says about the search, where nothing is found.
func TestWhatASearchSays(t *testing.T) {
	n := loopbackNet(t)
	wasS, wasM, wasK := ssdpSweep, mdnsSweep, knock
	defer func() { ssdpSweep, mdnsSweep, knock = wasS, wasM, wasK }()
	var mu sync.Mutex
	var tried []string
	knock = func(_ context.Context, _, addr string) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		tried = append(tried, addr)
		return nil, errOff
	}
	find := func(nets ...Network) (Shortfall, error) {
		tried = nil
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, short, err := Find(ctx, nets)
		return short, err
	}
	rokus := func() (n int) {
		for _, a := range tried {
			if strings.HasSuffix(a, ":8060") {
				n++
			}
		}
		return n
	}
	silent := device(t, "127.77.0.2", 0, func(int, []byte) []string { return nil })
	ssdpSweep, mdnsSweep = quick(silent), quick(silent)
	ssdpSweep.packets = nil
	mdnsSweep.packets = nil

	// A Roku's port is tried only at one address
	if short, err := find(n); short.Answered || err != nil || len(tried) == 0 || rokus() != 0 {
		t.Errorf("a network: %+v, %v, tried %q", short, err, tried)
	}
	one := network("127.77.0.1", "127.77.0.3/32")
	one.Link = n.Link
	if _, err := find(one); err != nil || rokus() != 1 {
		t.Errorf("one address: %v, tried %q", err, tried)
	}

	// One of the two searches was enough
	bad := ssdpSweep
	bad.group = netip.AddrPortFrom(bad.group.Addr(), 0) // nothing can be sent there
	bad.packets = [][]byte{[]byte("x")}
	good := ssdpSweep
	ssdpSweep = bad
	if _, err := find(n); err != nil {
		t.Errorf("with mDNS alone: %v", err)
	}
	ssdpSweep, mdnsSweep = good, bad
	if _, err := find(n); err != nil {
		t.Errorf("with SSDP alone: %v", err)
	}
	ssdpSweep = bad
	if _, err := find(n); err == nil {
		t.Error("with neither, it says nothing")
	}
	ssdpSweep, mdnsSweep = good, good

	many := []Network{network("127.77.0.1", "127.77.0.0/22"), network("127.78.0.1", "127.78.0.0/22"), network("127.79.0.1", "127.79.0.0/22")}
	if _, unasked := batches(many); unasked == 0 {
		t.Fatal("these aren't too many addresses")
	} else if short, _ := find(many...); short.Unasked != unasked {
		t.Errorf("%d addresses unasked, it says %d", unasked, short.Unasked)
	}
}
