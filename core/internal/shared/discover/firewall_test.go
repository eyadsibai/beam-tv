//go:build linux || darwin

package discover

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
)

// Android TV can advertise only its Android remote service, without Google Cast.
func TestFirewallDiscoveryAndroidWithoutCast(t *testing.T) {
	n := loopbackNet(t)
	oldSSDP, oldMDNS := ssdpSweep, mdnsSweep
	defer func() { ssdpSweep, mdnsSweep = oldSSDP, oldMDNS }()
	owner := wire("Bedroom." + AndroidTVService)
	txt := []byte("bt=aa:bb:cc:dd:ee:ff")
	answer := message(
		rr(wire(AndroidTVService), typePTR, owner),
		rr(owner, typeSRV, append([]byte{0, 0, 0, 0, 0x19, 0x42}, wire("elsewhere.local")...)),
		rr(owner, typeTXT, append([]byte{byte(len(txt))}, txt...)),
	)
	ssdpSweep = quick(device(t, "127.77.0.2", 0, func(int, []byte) []string { return nil }))
	mdnsSweep = quick(device(t, "127.77.0.2", 0, func(_ int, packet []byte) []string {
		if bytes.Equal(packet, question(AndroidTVService)) {
			return []string{string(answer)}
		}
		return nil
	}))
	got, _, err := Find(context.Background(), []Network{n})
	if err != nil || len(got) != 1 || got[0].IP != "127.77.0.2" || got[0].Kind != "androidtv" || got[0].Name != "Bedroom" || !got[0].CanControl {
		t.Fatalf("Android service not found at its answering address: %+v, %v", got, err)
	}
}

// An Android Remote advertisement supplements discovery, but cannot relabel a
// device which already has a distinct TV or speaker kind.
func TestFirewallDiscoveryAndroidDoesNotOverrideKnownDevices(t *testing.T) {
	n := loopbackNet(t)
	oldSSDP, oldMDNS, oldKnock, oldAsker := ssdpSweep, mdnsSweep, knock, asker
	defer func() { ssdpSweep, mdnsSweep, knock, asker = oldSSDP, oldMDNS, oldKnock, oldAsker }()
	owner := wire("Wrong room." + AndroidTVService)
	answer := message(rr(wire(AndroidTVService), typePTR, owner),
		rr(owner, typeSRV, append([]byte{0, 0, 0, 0, 0x19, 0x42}, wire("room.local")...)))
	fixtures := []struct {
		ip, kind, name, description string
	}{
		{"127.77.0.2", "lg", "LG room", "<manufacturer>LG Electronics</manufacturer><serviceType>AVTransport</serviceType>"},
		{"127.77.0.3", "samsung", "Samsung room", "<manufacturer>Samsung</manufacturer>"},
		{"127.77.0.4", "sonos", "Sonos room", "<manufacturer>Sonos</manufacturer>"},
		{"127.77.0.5", "heos", "HEOS room", "<deviceType>urn:schemas-denon-com:device:ACT-Denon:1</deviceType>"},
		{"127.77.0.6", "musiccast", "MusicCast room", "<yamaha:X_yxcControlURL>/YamahaExtendedControl/v1/</yamaha:X_yxcControlURL>"},
	}
	ssdpPort, mdnsPort := 0, 0
	for _, fixture := range fixtures {
		ssdpPort = device(t, fixture.ip, ssdpPort, func(int, []byte) []string {
			return []string{"LOCATION: http://" + fixture.ip + "/describe\r\n"}
		})
		mdnsPort = device(t, fixture.ip, mdnsPort, func(_ int, packet []byte) []string {
			if bytes.Equal(packet, question(AndroidTVService)) {
				return []string{string(answer)}
			}
			return nil
		})
	}
	ssdpSweep, mdnsSweep = quick(ssdpPort), quick(mdnsPort)
	knock = func(context.Context, string, string) (net.Conn, error) { return nil, errOff }
	asker = &http.Client{Transport: discoveryRoundTripper(func(r *http.Request) (*http.Response, error) {
		for _, fixture := range fixtures {
			if r.URL.Hostname() == fixture.ip && r.URL.Path == "/describe" {
				body := "<friendlyName>" + fixture.name + "</friendlyName>" + fixture.description
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
		}
		return nil, errOff
	})}
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil || len(got) != len(fixtures) {
		t.Fatalf("discovery missed a known device: %+v, %v", got, err)
	}
	byIP := map[string]Device{}
	for _, d := range got {
		byIP[d.IP] = d
	}
	for _, fixture := range fixtures {
		d := byIP[fixture.ip]
		if d.Kind != fixture.kind || d.Name != fixture.name {
			t.Errorf("Android advertisement overrode %s: %+v", fixture.kind, d)
		}
	}
}

// No UDP announcement or SSDP description is required to find a Cast display
// that has a listening Cast port and answers the setup API's display capability.
func TestFirewallDiscoveryCastWithoutMulticast(t *testing.T) {
	n := loopbackNet(t)
	oldSSDP, oldMDNS := ssdpSweep, mdnsSweep
	defer func() { ssdpSweep, mdnsSweep = oldSSDP, oldMDNS }()
	ssdpSweep = quick(device(t, "127.77.0.2", 0, func(int, []byte) []string { return nil }))
	mdnsSweep = quick(device(t, "127.77.0.2", 0, func(int, []byte) []string { return nil }))
	sim, err := castsim.Start(castsim.Options{Host: "127.77.0.3"})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	got, _, err := Find(context.Background(), []Network{n})
	if err != nil || len(got) != 1 || got[0].IP != sim.Host() || got[0].Kind != "chromecast" || got[0].Name != castsim.Name || got[0].Model != castsim.Model || !got[0].CanCast {
		t.Fatalf("Cast setup API display not discovered: %+v, %v", got, err)
	}
	state := sim.State()
	if messages, _ := state.Get("messages").([]any); len(messages) != 0 {
		t.Fatal("discovery opened the Cast control protocol")
	}
}

func TestCastSetupKeepsOnlyAnExistingDisplayAdvertisementID(t *testing.T) {
	loopbackNet(t) // skips where only 127.0.0.1 is there
	sim, err := castsim.Start(castsim.Options{Host: "127.77.0.3"})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	ip := netip.MustParseAddr(sim.Host())
	const id = "01234567-89ab-cdef-0123-456789abcdef"
	for _, tc := range []struct {
		name string
		side *Cast
		want string
	}{
		{"setup API alone", nil, ""},
		{"audio advertisement", &Cast{ID: id, Name: "Speaker"}, ""},
		{"display advertisement", &Cast{ID: id, Name: "Display", Video: true}, id},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := setupCast(context.Background(), ip, tc.side, true)
			if got == nil || !got.Video || got.ID != tc.want || got.Model == "" {
				t.Fatalf("display identity did not follow its original advertisement: %+v", got)
			}
		})
	}
}

// Exercise the same prefix selection as Networks with an invented interface,
// translating its selected prefix to loopback for the actual UDP witness.
func TestFirewallDiscoveryUnicastBeyondOwn24(t *testing.T) {
	loopbackNet(t) // macOS's single loopback address cannot host this fixture.
	selection := networksOf("eth0", net.FlagUp, []net.Addr{
		&net.IPNet{IP: net.IPv4(10, 1, 2, 3), Mask: net.CIDRMask(22, 32)},
	})
	if len(selection) != 1 {
		t.Fatalf("simulated network selection: %+v", selection)
	}
	n := network("127.77.2.1", "127.77.0.0/22")
	n.Search = netip.PrefixFrom(n.Own, selection[0].Search.Bits()).Masked()
	const remote = "127.77.3.77"

	oldSSDP, oldMDNS, oldKnock := ssdpSweep, mdnsSweep, knock
	defer func() { ssdpSweep, mdnsSweep, knock = oldSSDP, oldMDNS, oldKnock }()
	ssdpSweep.group = netip.AddrPortFrom(ssdpSweep.group.Addr(), uint16(device(t, remote, 0, func(int, []byte) []string { return nil })))
	owner := wire("Far room." + AndroidTVService)
	answer := message(rr(wire(AndroidTVService), typePTR, owner),
		rr(owner, typeSRV, append([]byte{0, 0, 0, 0, 0x19, 0x42}, wire("room.local")...)))
	// This socket is bound to the specific address, with no multicast
	// membership. Only a directed query to the other /24 can reach it.
	mdnsPort := device(t, remote, 0, func(_ int, packet []byte) []string {
		if bytes.Equal(packet, question(AndroidTVService)) {
			return []string{string(answer)}
		}
		return nil
	})
	mdnsSweep.group = netip.AddrPortFrom(mdnsSweep.group.Addr(), uint16(mdnsPort))
	// Even when all optional TCP probes stall, the UDP sweep completes
	// both batches and keeps the remainder of the 12-second search budget.
	var probed atomic.Int32
	knock = func(ctx context.Context, _, _ string) (net.Conn, error) {
		probed.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	got, short, err := Find(context.Background(), []Network{n})
	if err != nil || len(got) != 1 || got[0].IP != remote || got[0].Kind != "androidtv" {
		t.Fatalf("direct discovery missed the TV beyond the local /24: %+v, %+v, %v", got, short, err)
	}
	if short.Unasked != 0 || short.Outside != 0 || short.TimedOut {
		t.Errorf("the /22 was only partially searched or lost its metadata budget: %+v", short)
	}
	if probed.Load() == 0 {
		t.Error("the optional port probe did not run")
	}
}

func TestFirewallDiscoveryLocal24First(t *testing.T) {
	n := network("127.77.2.1", "127.77.0.0/22")
	n.start = 500
	all, left := batches([]Network{n})
	if left != 0 {
		t.Fatalf("some of the /22 were omitted: %d", left)
	}
	near := netip.PrefixFrom(n.Own, 24).Masked()
	// Its first and last addresses are valid within the containing /22.
	if len(all) != 2 || len(all[0]) < 255 {
		t.Fatalf("unexpected batch layout: %d batches", len(all))
	}
	for _, target := range all[0][:255] {
		if !near.Contains(target.addr) {
			t.Fatalf("remote address %s tried before the local /24", target.addr)
		}
	}
}

func TestFirewallDiscoveryPortProbesLeaveTimeForMetadata(t *testing.T) {
	n := loopbackNet(t)
	oldSSDP, oldMDNS, oldKnock := ssdpSweep, mdnsSweep, knock
	defer func() { ssdpSweep, mdnsSweep, knock = oldSSDP, oldMDNS, oldKnock }()
	ssdpSweep = quick(device(t, "127.77.0.2", 0, func(int, []byte) []string { return nil }))
	mdnsSweep = quick(device(t, "127.77.0.2", 0, func(int, []byte) []string { return nil }))
	knock = func(ctx context.Context, _, addr string) (net.Conn, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 7400*time.Millisecond {
			t.Errorf("optional port probe %s consumed the metadata budget", addr)
		}
		return nil, errOff
	}
	Find(context.Background(), []Network{n})
}

// A receiver that only answers its control port must still be found in the
// other half of a firewall-filtered /22.
func TestFirewallDiscoveryPortWindowReachesFarAddress(t *testing.T) {
	loopbackNet(t)
	if knocksAtOnce(4) < 4*askedAtOnce {
		t.Skip("file-descriptor limit below the fixture's socket budget")
	}
	n := network("127.77.2.1", "127.77.0.0/22")
	remote := netip.MustParseAddr("127.77.3.77")
	oldSSDP, oldMDNS, oldKnock := ssdpSweep, mdnsSweep, knock
	defer func() { ssdpSweep, mdnsSweep, knock = oldSSDP, oldMDNS, oldKnock }()
	// The remote accepts its native control port but never sends a UDP
	// answer. Keep the sweep on loopback, using actual listening sockets.
	ssdpSweep.group = netip.AddrPortFrom(ssdpSweep.group.Addr(), uint16(device(t, remote.String(), 0, func(int, []byte) []string { return nil })))
	mdnsSweep.group = netip.AddrPortFrom(mdnsSweep.group.Addr(), uint16(device(t, remote.String(), 0, func(int, []byte) []string { return nil })))
	var mu sync.Mutex
	primary := map[string]bool{}
	knock = func(ctx context.Context, _, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if port == "3001" {
			mu.Lock()
			primary[host] = true
			mu.Unlock()
			if host == remote.String() {
				c, other := net.Pipe()
				other.Close()
				return c, nil
			}
		}
		wait, cancel := context.WithTimeout(ctx, knockWait)
		defer cancel()
		<-wait.Done()
		return nil, wait.Err()
	}
	got, short, err := Find(t.Context(), []Network{n})
	if err != nil || len(got) != 1 || got[0].IP != remote.String() || got[0].Kind != "lg" || len(primary) != len(n.hosts()) {
		t.Fatalf("far TCP-only receiver missed or first-port coverage incomplete: %d of %d addresses, %+v, %v", len(primary), len(n.hosts()), got, err)
	}
	if short.TimedOut || short.Unasked != 0 || short.Outside != 0 {
		t.Errorf("the full directed search was curtailed: %+v", short)
	}
}

// Small networks fit all their attempts in the socket cap. Port probes do
// not wait for already-started connections to finish.
func TestFirewallDiscoverySmallPortPassesOverlap(t *testing.T) {
	n := loopbackNet(t)
	ports := []int{lgPort, samsungPort, androidPort, castPort}
	want := int32(len(n.hosts()) * len(ports))
	if knocksAtOnce(4) < int(want) {
		t.Skip("file-descriptor limit below the fixture's socket budget")
	}
	old := knock
	defer func() { knock = old }()
	ready := make(chan struct{})
	var started atomic.Int32
	knock = func(ctx context.Context, _, _ string) (net.Conn, error) {
		if started.Add(1) == want {
			close(ready)
		}
		select {
		case <-ready:
		case <-ctx.Done():
		}
		return nil, errOff
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	openPorts(ctx, []Network{n}, ports...)
	if started.Load() != want {
		t.Errorf("small network's port attempts did not overlap: %d of %d", started.Load(), want)
	}
}

// Filtered TCP ports take their full dial timeout. The existing sweep window
// must still allow all four ports on every eligible address, even on a /22.
func TestFirewallDiscoveryFourPortsEveryAddress(t *testing.T) {
	// A busy machine sends slower than knockPause says. TestKnocks holds that a whole
	// batch fits in knockFor; this is about which addresses are asked, so it isn't cut off by that.
	defer func(d time.Duration) { knockFor = d }(knockFor)
	knockFor = 3 * time.Second
	var limit syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit) == nil && limit.Cur < uint64(4*askedAtOnce+256) {
		t.Skip("file-descriptor limit below a full four-port batch")
	}
	for _, bits := range []int{24, 23, 22} {
		t.Run(fmt.Sprintf("/%d", bits), func(t *testing.T) {
			own := netip.MustParseAddr("127.77.2.1")
			prefix := netip.PrefixFrom(own, bits).Masked()
			n := Network{Own: own, Link: prefix, Search: prefix}
			ports := []int{lgPort, samsungPort, androidPort, castPort}
			hosts := n.hosts()
			old := knock
			defer func() { knock = old }()
			var mu sync.Mutex
			tried := map[string]int{}
			knock = func(ctx context.Context, _, address string) (net.Conn, error) {
				mu.Lock()
				tried[address]++
				mu.Unlock()
				wait, cancel := context.WithTimeout(ctx, knockWait)
				defer cancel()
				<-wait.Done()
				return nil, wait.Err()
			}
			budget := 3400 * time.Millisecond
			if bits == 22 {
				budget = portProbeTimeout
			}
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			defer cancel()
			start := time.Now()
			if found := openPorts(ctx, []Network{n}, ports...); len(found) != 0 {
				t.Errorf("filtered probes gave a false device: %v", found)
			}
			for _, port := range ports {
				count := 0
				for _, a := range hosts {
					address := net.JoinHostPort(a.String(), strconv.Itoa(port))
					if n := tried[address]; n > 0 {
						count++
						if n != 1 {
							t.Errorf("%s tried %d times", address, n)
						}
					}
				}
				if count != len(hosts) {
					t.Errorf("port %d reached %d/%d addresses in %v", port, count, len(hosts), time.Since(start))
				}
			}
			if want := len(hosts) * len(ports); len(tried) != want {
				t.Errorf("tried %d distinct address/port pairs, want %d", len(tried), want)
			}
			t.Logf("%d attempts completed in %v", len(tried), time.Since(start))
		})
	}
}

// The directed batch cap protects the machine's neighbor cache. A full
// batch starts all its TCP attempts within a second, four seconds apart.
func TestFirewallDiscoveryTCPBatchPressure(t *testing.T) {
	loopbackNet(t)
	if knocksAtOnce(4) < 4*askedAtOnce {
		t.Skip("file-descriptor limit below the fixture's socket budget")
	}
	for _, tc := range []struct {
		name  string
		ports []int
		mixed bool
	}{
		{"first port only", []int{lgPort}, false},
		{"all ports", []int{lgPort, samsungPort, androidPort, castPort}, false},
		{"mixed primary response times", []int{lgPort}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := network("127.77.2.1", "127.77.0.0/22")
			all, _ := batches([]Network{n})
			first := map[string]bool{}
			for _, target := range all[0] {
				first[target.addr.String()] = true
			}
			old := knock
			defer func() { knock = old }()
			type attempt struct {
				host string
				at   time.Time
			}
			var mu sync.Mutex
			var tried []attempt
			primary := map[string]bool{}
			knock = func(ctx context.Context, _, address string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				mu.Lock()
				tried = append(tried, attempt{host, time.Now()})
				if port == "3001" {
					primary[host] = true
				}
				mu.Unlock()
				// The first batch's filtered ports stall. The second
				// batch's closed ports return immediately, so it can
				// consume the remaining slots faster than a stalled batch.
				if tc.mixed && !first[host] {
					return nil, errOff
				}
				wait, cancel := context.WithTimeout(ctx, knockWait)
				defer cancel()
				<-wait.Done()
				return nil, wait.Err()
			}
			ctx, cancel := context.WithTimeout(t.Context(), portProbeTimeout)
			defer cancel()
			openPorts(ctx, []Network{n}, tc.ports...)
			if len(primary) != len(n.hosts()) {
				t.Errorf("first port only covered %d of %d addresses", len(primary), len(n.hosts()))
			}
			maxSeen := 0
			for _, end := range tried {
				unique := map[string]bool{}
				for _, a := range tried {
					if !a.at.After(end.at) && end.at.Sub(a.at) < 3*time.Second {
						unique[a.host] = true
					}
				}
				maxSeen = max(maxSeen, len(unique))
			}
			t.Logf("first-port addresses: %d; maximum distinct TCP addresses in 3s: %d", len(primary), maxSeen)
			if maxSeen > askedAtOnce {
				t.Errorf("TCP pressure: %d distinct addresses in one 3-second window; cap %d", maxSeen, askedAtOnce)
			}
		})
	}
}

func TestFirewallDiscoveryProbeBounds(t *testing.T) {
	for _, ports := range []int{4, 7} {
		if n := knocksAtOnce(ports); n > ports*askedAtOnce {
			t.Errorf("at most %d ports per batch simultaneously, got %d connections", ports, n)
		}
	}
	if n := maxBatches * askedAtOnce; n > 1024 {
		t.Errorf("at most 1024 directed addresses in a search, got %d", n)
	}
}

func TestFirewallDiscoveryAndroidClaimIsUntrusted(t *testing.T) {
	ip := netip.MustParseAddr("127.77.0.2")
	answers := []Answer{{From: ip, Services: []Service{
		{Type: AndroidTVService, Name: "Different service", Port: 1234, TXT: map[string]string{"bt": "aa:bb:cc:dd:ee:ff"}},
		{Type: AndroidTVService, Name: "Room", Port: androidPort, TXT: map[string]string{"bt": "ff:ff:ff:ff:ff:ff"}},
	}}}
	got := Androids(answers)
	if len(got) != 1 || got[ip].Name != "Room" || got[ip].AdvertisedMAC != "" {
		t.Fatalf("invalid service or multicast hardware address was trusted: %+v", got)
	}
	answers[0].Services[1].TXT["bt"] = "AA:BB:CC:DD:EE:FF"
	if got := Androids(answers)[ip]; got.AdvertisedMAC != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("missing unverified Android advertisement: %+v", got)
	}
}

type discoveryRoundTripper func(*http.Request) (*http.Response, error)

func (f discoveryRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestFirewallDiscoveryWholeSearchDeadline(t *testing.T) {
	n := loopbackNet(t)
	oldSSDP, oldMDNS, oldKnock, oldAsker := ssdpSweep, mdnsSweep, knock, asker
	defer func() { ssdpSweep, mdnsSweep, knock, asker = oldSSDP, oldMDNS, oldKnock, oldAsker }()
	ssdpSweep = quick(device(t, "127.77.0.2", 0, func(int, []byte) []string {
		return []string{"LOCATION: http://127.77.0.2/describe\r\nST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n"}
	}))
	mdnsSweep = quick(device(t, "127.77.0.2", 0, func(int, []byte) []string { return nil }))
	knock = func(context.Context, string, string) (net.Conn, error) { return nil, errOff }
	var checked atomic.Bool
	// The transport receives Find's context without the HTTP client's
	// independent timeout, so the whole search deadline is tested after
	// the separate port-probe window has ended.
	asker = &http.Client{Transport: discoveryRoundTripper(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) > discoveryTimeout {
			t.Error("description request lacks the whole-search deadline")
		}
		checked.Store(true)
		return nil, errOff
	})}
	Find(context.Background(), []Network{n})
	if !checked.Load() {
		t.Error("the description request was never made")
	}
}

func TestFirewallDiscoveryKeepsObservedRepliesAtDeadline(t *testing.T) {
	n := loopbackNet(t)
	oldSSDP, oldMDNS, oldKnock := ssdpSweep, mdnsSweep, knock
	defer func() { ssdpSweep, mdnsSweep, knock = oldSSDP, oldMDNS, oldKnock }()
	ssdpSweep = quick(device(t, "127.77.0.2", 0, func(int, []byte) []string { return nil }))
	owner := wire("Room." + AndroidTVService)
	answer := message(rr(wire(AndroidTVService), typePTR, owner),
		rr(owner, typeSRV, append([]byte{0, 0, 0, 0, 0x19, 0x42}, wire("room.local")...)))
	const devices = 5
	port := 0
	for _, ip := range []string{"127.77.0.2", "127.77.0.3", "127.77.0.4", "127.77.0.5", "127.77.0.6"} {
		port = device(t, ip, port, func(_ int, packet []byte) []string {
			if bytes.Equal(packet, question(AndroidTVService)) {
				return []string{string(answer)}
			}
			return nil
		})
	}
	mdnsSweep = quick(port)
	var active atomic.Int32
	knock = func(ctx context.Context, _, _ string) (net.Conn, error) {
		if ctx.Err() != nil {
			t.Error("a new port probe started after cancellation")
		}
		active.Add(1)
		defer active.Add(-1)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	got, _, err := Find(ctx, []Network{n})
	if err != nil || len(got) != devices {
		t.Errorf("deadline discarded received Android advertisements: %d of %d (%v)", len(got), devices, err)
	}
	for _, d := range got {
		if d.Kind != "androidtv" {
			t.Errorf("unexpected observed device type %q", d.Kind)
		}
	}
	if active.Load() != 0 {
		t.Errorf("%d port probes outlived the search", active.Load())
	}
}

func TestFirewallDiscoveryCanceledSendDoesNotWrite(t *testing.T) {
	receiver, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := send(ctx, sender, []byte("test"), receiver.LocalAddr().(*net.UDPAddr).AddrPort(), time.Now().Add(time.Second)); err != context.Canceled {
		t.Errorf("canceled send: %v", err)
	}
	receiver.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if n, _, err := receiver.ReadFromUDP(make([]byte, 16)); err == nil {
		t.Errorf("a canceled search sent %d bytes", n)
	}
}

// A system's timer may wake late, as a busy Mac's does: 5 ms for the 3 that were asked. That mustn't
// add up, or the time is over before the last ports are asked on a large network (#780). After a
// longer stop the knocks don't all come at once either.
func TestKnocksKeepToTheClock(t *testing.T) {
	start := time.Unix(1000, 0)
	now, next, late := start, start, 2300*time.Microsecond
	for range 7 * askedAtOnce / knockBurst { // as many as a whole batch of seven ports has
		next = nextBurst(next, now, knockPause)
		if next.After(now) {
			now = next.Add(late)
		}
	}
	if took := now.Sub(start); took > 750*time.Millisecond {
		t.Errorf("a batch's knocks took %v with a timer that wakes late, of the %v there are", took, knockFor)
	}
	now = now.Add(400 * time.Millisecond)
	atOnce := 0
	for next = nextBurst(next, now, knockPause); !next.After(now); next = nextBurst(next, now, knockPause) {
		atOnce++
	}
	if atOnce > 10 {
		t.Errorf("%d bursts without a pause after a stop of 400 ms, want at most 10", atOnce)
	}
}
