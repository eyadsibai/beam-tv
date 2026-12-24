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
	"syscall"
	"testing"
	"time"

	heossim "github.com/eyadsibai/rimokon/core/internal/sim/heos"
	musiccastsim "github.com/eyadsibai/rimokon/core/internal/sim/musiccast"
	sonossim "github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// Disable SSDP replies without shortening the TCP stage. Each fixture runs on
// an address of its own, so only a device's own endpoint may describe it.
func speakerSearch(t *testing.T) Network {
	t.Helper()
	n := loopbackNet(t)
	oldSSDP, oldMDNS, oldKnock, oldAsker := ssdpSweep, mdnsSweep, knock, asker
	t.Cleanup(func() { ssdpSweep, mdnsSweep, knock, asker = oldSSDP, oldMDNS, oldKnock, oldAsker })
	ssdpSweep = quick(device(t, "127.77.0.6", 0, func(int, []byte) []string { return nil }))
	mdnsSweep = quick(device(t, "127.77.0.6", 0, func(int, []byte) []string { return nil }))
	return n
}

func sonosAt(t *testing.T, host, name string) *sonossim.Sim {
	t.Helper()
	s, err := sonossim.Start(sonossim.Options{Host: host, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func heosAt(t *testing.T, host string) *heossim.Sim {
	t.Helper()
	s, err := heossim.Start(heossim.Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// A normal test user cannot always bind TCP 80. Keep the requested logical
// endpoint and route only that loopback test address to its simulator's port.
func musiccastAt(t *testing.T, host string) *musiccastsim.Sim {
	t.Helper()
	s, err := musiccastsim.Start(musiccastsim.Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	logical, fixture := net.JoinHostPort(host, "80"), net.JoinHostPort(host, strconv.Itoa(s.Port()))
	dial := knock
	knock = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == logical {
			addr = fixture
		}
		return dial(ctx, network, addr)
	}
	transport := asker.Transport.(*http.Transport).Clone()
	oldDial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == logical {
			addr = fixture
		}
		return oldDial(ctx, network, addr)
	}
	asker = &http.Client{Transport: transport, Timeout: asker.Timeout, CheckRedirect: asker.CheckRedirect}
	t.Cleanup(transport.CloseIdleConnections)
	return s
}

func TestSpeakerDiscoveryWithoutSSDP(t *testing.T) {
	n := speakerSearch(t)
	sonos := sonosAt(t, "127.77.0.2", "Lounge")
	heos := heosAt(t, "127.77.0.3")
	yamaha := musiccastAt(t, "127.77.0.4")
	// An arbitrary HTTP server at the usual Sonos port is not a speaker.
	l, err := net.Listen("tcp4", "127.77.0.5:1400")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "<html><manufacturer>Sonos</manufacturer><modelName>Other site</modelName></html>")
	})}
	go server.Serve(l)
	t.Cleanup(func() { server.Close() })
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][3]string{
		sonos.Host():  {"sonos", "Lounge", "Sonos One"},
		heos.Host():   {"heos", "Den", "HEOS 1"},
		yamaha.Host(): {"musiccast", "MusicCast room", "WXC-50"},
	}
	checkSpeakers(t, got, want)
	for _, call := range heos.State().Calls {
		if call != "heos://player/get_players" {
			t.Errorf("private discovery sent a HEOS command: %s", call)
		}
	}
	for _, act := range sonos.State().Actions {
		if act.Action != "GetZoneGroupState" {
			t.Errorf("discovery sent a Sonos control: %+v", act)
		}
	}
	for _, req := range yamaha.State().Requests {
		if req.Path != "/YamahaExtendedControl/v1/system/getDeviceInfo" && req.Path != "/YamahaExtendedControl/v1/system/getNetworkStatus" {
			t.Errorf("unexpected MusicCast request %s", req.Path)
		}
	}
}

func checkSpeakers(t *testing.T, got []Device, want map[string][3]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("discovered %d devices, expected %d: %+v", len(got), len(want), got)
	}
	for _, d := range got {
		if fields, ok := want[d.IP]; !ok || fields != [3]string{d.Kind, d.Name, d.Model} {
			t.Errorf("unexpected device %+v", d)
		}
		delete(want, d.IP)
	}
	if len(want) != 0 {
		t.Errorf("speakers not found: %v", want)
	}
}

// A Sonos advertises _sonos._tcp (often on its TLS port 1443), and HEOS
// _heos-audio._tcp. Treat their advertisements as hints for a read-only query
// at the packet sender's own fixed description/control endpoint.
func advertiseSpeaker(t *testing.T, host string, port int, service string, srvPort int) int {
	t.Helper()
	owner := wire("Room." + service)
	packet := message(rr(wire(service), typePTR, owner),
		rr(owner, typeSRV, append([]byte{0, 0, 0, 0, byte(srvPort >> 8), byte(srvPort)}, wire("elsewhere.local")...)),
		rr(owner, typeTXT, []byte{0}),
	)
	return device(t, host, port, func(_ int, req []byte) []string {
		if bytes.Equal(req, question(service)) {
			return []string{string(packet)}
		}
		return nil
	})
}

func TestSpeakerDiscoveryMDNSWithoutOpenPort(t *testing.T) {
	n := speakerSearch(t)
	sonos := sonosAt(t, "127.77.0.2", "Lounge")
	heos := heosAt(t, "127.77.0.3")
	port := advertiseSpeaker(t, sonos.Host(), 0, "_sonos._tcp.local", 1443)
	port = advertiseSpeaker(t, heos.Host(), port, "_heos-audio._tcp.local", 1255)
	// This sender has no Sonos description, even though it repeats the name
	// and points to a target outside its own address.
	port = advertiseSpeaker(t, "127.77.0.4", port, "_sonos._tcp.local", 1443)
	mdnsSweep = quick(port)
	knock = func(context.Context, string, string) (net.Conn, error) { return nil, errOff }
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil {
		t.Fatal(err)
	}
	checkSpeakers(t, got, map[string][3]string{sonos.Host(): {"sonos", "Lounge", "Sonos One"}, heos.Host(): {"heos", "Den", "HEOS 1"}})
}

func TestSpeakerDiscoverySonosGroupOnce(t *testing.T) {
	n := speakerSearch(t)
	member := sonosAt(t, "127.77.0.2", "Bedroom")
	leader := sonosAt(t, "127.77.0.3", "Lounge")
	separate := sonosAt(t, "127.77.0.4", "Lounge") // same name, different topology
	sonossim.Group(leader, member)
	port := advertiseSpeaker(t, member.Host(), 0, "_sonos._tcp.local", 1443)
	port = advertiseSpeaker(t, leader.Host(), port, "_sonos._tcp.local", 1443)
	mdnsSweep = quick(port)
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil {
		t.Fatal(err)
	}
	checkSpeakers(t, got, map[string][3]string{leader.Host(): {"sonos", "Lounge", "Sonos One"}, separate.Host(): {"sonos", "Lounge", "Sonos One"}})
	for _, d := range got {
		if d.IP == leader.Host() && !d.AtAddress(member.Host()) {
			t.Errorf("the group lost its confirmed member address")
		}
	}
}

func TestSpeakerDiscoveryHEOSGroupOnce(t *testing.T) {
	n := speakerSearch(t)
	member := heosAt(t, "127.77.0.2")
	leader := heosAt(t, "127.77.0.3")
	players := []any{
		map[string]any{"ip": member.Host(), "pid": -12, "gid": -13, "name": "Member", "model": "HEOS 1"},
		map[string]any{"ip": leader.Host(), "pid": -13, "gid": -13, "name": "Leader", "model": "HEOS 3"},
		map[string]any{"ip": "192.0.2.77", "pid": -14, "gid": -13, "name": "Not contacted", "model": "HEOS 5"},
	}
	for _, s := range []*heossim.Sim{member, leader} {
		if err := s.Set(map[string]any{"players": players}); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil {
		t.Fatal(err)
	}
	checkSpeakers(t, got, map[string][3]string{leader.Host(): {"heos", "Leader", "HEOS 3"}})
}

func TestSpeakerDiscoveryLargeHEOSGroupKeepsOwnRows(t *testing.T) {
	n := speakerSearch(t)
	member := heosAt(t, "127.77.0.2")
	leader := heosAt(t, "127.77.0.3")
	players := []any{
		map[string]any{"ip": member.Host(), "pid": -12, "gid": -13, "name": "Member", "model": "HEOS 1"},
		map[string]any{"ip": leader.Host(), "pid": -13, "gid": -13, "name": "Leader", "model": "HEOS 3"},
	}
	for i := 1; i <= 128; i++ {
		players = append(players, map[string]any{"ip": fmt.Sprintf("192.0.2.%d", i), "pid": i, "gid": -13, "name": "Other", "model": "HEOS 1"})
	}
	for _, s := range []*heossim.Sim{member, leader} {
		if err := s.Set(map[string]any{"players": players}); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil {
		t.Fatal(err)
	}
	checkSpeakers(t, got, map[string][3]string{leader.Host(): {"heos", "Leader", "HEOS 3"}, member.Host(): {"heos", "Member", "HEOS 1"}})
}

func TestSpeakerDiscoveryDoesNotRelabelKnownTV(t *testing.T) {
	n := speakerSearch(t)
	s := sonosAt(t, "127.77.0.2", "Lounge")
	ssdpSweep = quick(device(t, s.Host(), 0, func(int, []byte) []string {
		return []string{"ST: urn:lge-com:service:webos-second-screen:1\r\n"}
	}))
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil || len(got) != 1 || got[0].Kind != "lg" {
		t.Fatalf("speaker probe relabeled a known TV: %+v, %v", got, err)
	}
}

// A group claim by only one device is insufficient to hide the other.
func TestSpeakerDiscoveryUnconfirmedGroupKeepsBoth(t *testing.T) {
	n := speakerSearch(t)
	member := sonosAt(t, "127.77.0.2", "Member")
	leader := sonosAt(t, "127.77.0.3", "Leader")
	sonossim.Group(leader, member)
	sonossim.Group(leader) // its own topology no longer includes the member
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil {
		t.Fatal(err)
	}
	checkSpeakers(t, got, map[string][3]string{leader.Host(): {"sonos", "Leader", "Sonos One"}, member.Host(): {"sonos", "Member", "Sonos One"}})
}

func TestSpeakerDiscoveryHEOSOtherPlayersAreNotLocal(t *testing.T) {
	n := speakerSearch(t)
	s := heosAt(t, "127.77.0.2")
	if err := s.Set(map[string]any{"players": []any{map[string]any{"ip": "192.0.2.3", "pid": 1, "name": "Other", "model": "HEOS 1"}}}); err != nil {
		t.Fatal(err)
	}
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil || len(got) != 0 {
		t.Fatalf("unverified HEOS player became a device: %+v, %v", got, err)
	}
}

func TestSpeakerDiscoveryEarlyMusicCastAPI(t *testing.T) {
	// Yamaha added device_id in API 1.17. The older specification's
	// getDeviceInfo example uses system_id with api_version 1.00.
	n := speakerSearch(t)
	const host = "127.77.0.2"
	knock = func(_ context.Context, _, address string) (net.Conn, error) {
		if address == host+":80" {
			c, peer := net.Pipe()
			peer.Close()
			return c, nil
		}
		return nil, errOff
	}
	asker = &http.Client{Transport: discoveryRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != host {
			return nil, errOff
		}
		body := `{"response_code":0,"model_name":"RX-V679","system_id":"SIMULATED","api_version":1.00}`
		if strings.HasSuffix(r.URL.Path, "getNetworkStatus") {
			body = `{"response_code":0,"network_name":"Old receiver"}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	got, _, err := Find(t.Context(), []Network{n})
	if err != nil {
		t.Fatal(err)
	}
	checkSpeakers(t, got, map[string][3]string{host: {"musiccast", "Old receiver", "RX-V679"}})
}

func TestSpeakerDiscoveryMusicCastRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, info, network string
	}{
		{"no protocol version", `{"response_code":0,"model_name":"Other","device_id":"x"}`, `{"response_code":0,"network_name":"Room"}`},
		{"no response code", `{"model_name":"WXC-50","device_id":"x","api_version":2.04}`, `{"response_code":0,"network_name":"Room"}`},
		{"refused device info", `{"response_code":3,"model_name":"WXC-50","device_id":"x","api_version":2.04}`, `{"response_code":0,"network_name":"Room"}`},
		{"missing device identity", `{"response_code":0,"model_name":"WXC-50","api_version":2.04}`, `{"response_code":0,"network_name":"Room"}`},
		{"blank device identity", `{"response_code":0,"model_name":"WXC-50","device_id":" ","api_version":2.04}`, `{"response_code":0,"network_name":"Room"}`},
		{"refused network status", `{"response_code":0,"model_name":"WXC-50","device_id":"x","api_version":2.04}`, `{"response_code":3,"network_name":"Room"}`},
		{"missing network name", `{"response_code":0,"model_name":"WXC-50","device_id":"x","api_version":2.04}`, `{"response_code":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := speakerSearch(t)
			ip := "127.77.0.2"
			knock = func(_ context.Context, _, address string) (net.Conn, error) {
				if address == ip+":80" {
					c, peer := net.Pipe()
					peer.Close()
					return c, nil
				}
				return nil, errOff
			}
			asker = &http.Client{Transport: discoveryRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Hostname() != ip {
					return nil, errOff
				}
				body := tc.info
				if strings.HasSuffix(r.URL.Path, "getNetworkStatus") {
					body = tc.network
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			got, _, err := Find(t.Context(), []Network{n})
			if err != nil || len(got) != 0 {
				t.Fatalf("host without a MusicCast description became a speaker: %+v, %v", got, err)
			}
		})
	}
	// The real simulator also exposes a malicious redirect mode. The request
	// must stop at the original endpoint, without visiting the destination.
	t.Run("redirect", func(t *testing.T) {
		n := speakerSearch(t)
		s := musiccastAt(t, "127.77.0.2")
		if err := s.Set(map[string]any{"mode": "redirect"}); err != nil {
			t.Fatal(err)
		}
		got, _, err := Find(t.Context(), []Network{n})
		if err != nil || len(got) != 0 || s.State().Redirected != 0 {
			t.Fatalf("redirect was treated as a speaker: %+v, %v; redirected=%d", got, err, s.State().Redirected)
		}
	})
}

// Generic HTTP ports can be plentiful. They must not occupy the enrichment
// workers before a known TV has been able to provide its description.
func TestSpeakerDiscoveryKeepsTVMetadataPriority(t *testing.T) {
	speakerSearch(t)
	n := network("127.77.0.1", "127.77.0.0/26")
	const tv = "127.77.0.62"
	ssdpSweep = quick(device(t, tv, 0, func(int, []byte) []string {
		return []string{"LOCATION: http://" + tv + "/describe\r\nST: urn:lge-com:service:webos-second-screen:1\r\n"}
	}))
	knock = func(_ context.Context, _, address string) (net.Conn, error) {
		if strings.HasSuffix(address, ":80") {
			c, peer := net.Pipe()
			peer.Close()
			return c, nil
		}
		return nil, errOff
	}
	asker = &http.Client{Transport: discoveryRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == tv && r.URL.Path == "/describe" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("<friendlyName>Known TV</friendlyName><modelName>Test Model</modelName>"))}, nil
		}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	got, _, err := Find(ctx, []Network{n})
	if err != nil || len(got) != 1 || got[0].IP != tv || got[0].Name != "Known TV" || got[0].Model != "Test Model" {
		t.Fatalf("generic HTTP hosts delayed a known TV's description: %+v, %v", got, err)
	}
}

// All seven TCP ports must be asked within the original network search
// windows even when every port waits for a retransmit and then times out.
func TestSpeakerDiscoverySevenPortsEveryAddress(t *testing.T) {
	var limit syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit) == nil && limit.Cur < uint64(7*askedAtOnce+256) {
		t.Skip("file-descriptor limit below a full seven-port batch")
	}
	for _, bits := range []int{24, 23, 22} {
		t.Run(fmt.Sprintf("/%d", bits), func(t *testing.T) {
			own := netip.MustParseAddr("127.77.2.1")
			prefix := netip.PrefixFrom(own, bits).Masked()
			n := Network{Own: own, Link: prefix, Search: prefix}
			ports := []int{3001, 8001, 6466, 8009, 1400, 1255, 80}
			hosts := n.hosts()
			old := knock
			defer func() { knock = old }()
			var mu sync.Mutex
			type attempt struct {
				host string
				at   time.Time
			}
			var starts []attempt
			tried := map[string]int{}
			knock = func(ctx context.Context, _, address string) (net.Conn, error) {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				mu.Lock()
				tried[address]++
				starts = append(starts, attempt{host, time.Now()})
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
				t.Errorf("timed-out probes found a device: %v", found)
			}
			for _, port := range ports {
				count := 0
				for _, a := range hosts {
					address := net.JoinHostPort(a.String(), strconv.Itoa(port))
					if num := tried[address]; num > 0 {
						count++
						if num != 1 {
							t.Errorf("%s tried %d times", address, num)
						}
					}
				}
				if count != len(hosts) {
					t.Errorf("port %d tried %d/%d addresses", port, count, len(hosts))
				}
			}
			if want := len(hosts) * len(ports); len(tried) != want {
				t.Errorf("tried %d pairs, want %d", len(tried), want)
			}
			// The rolling bound counts distinct addresses rather than sockets.
			inWindow := map[string]int{}
			first, maxSeen := 0, 0
			for _, event := range starts {
				for event.at.Sub(starts[first].at) >= 3*time.Second {
					addr := starts[first].host
					inWindow[addr]--
					if inWindow[addr] == 0 {
						delete(inWindow, addr)
					}
					first++
				}
				inWindow[event.host]++
				maxSeen = max(maxSeen, len(inWindow))
			}
			if maxSeen > askedAtOnce {
				t.Errorf("%d distinct addresses started in three seconds, want <=%d", maxSeen, askedAtOnce)
			}
			t.Logf("%d attempts completed in %v, maximum distinct addresses in 3s: %d", len(tried), time.Since(start), maxSeen)
		})
	}
}
