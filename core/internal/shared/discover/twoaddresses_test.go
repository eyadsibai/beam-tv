package discover

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A TV on cable and Wi-Fi (#246): two addresses on one network, a and b. It may answer a search
// from either, naming its description at either. The device is found at the description's
// address once a search there is answered from either address with the same device id, and the
// description there has that id too. Nothing else is asked or fetched elsewhere.

const (
	labA     = "127.77.0.2"
	labB     = "127.77.0.3"
	labOther = "127.77.0.4" // another device on the network
	labOwn   = "127.77.0.1" // this computer's own (loopbackNet)
	labAway  = "127.78.0.2" // off the network
)

// lab is a loopback network with SSDP answered at one port on each of its devices' addresses.
type lab struct {
	t       *testing.T
	n       Network
	port    int
	mu      sync.Mutex
	fetched map[string]int // each description's path, by address: how often it was fetched
	asked   map[string]int // how many SSDP requests came to each address
	ports   map[int]bool   // source ports used to ask the lab by SSDP
}

func newLab(t *testing.T) *lab {
	l := &lab{t: t, n: loopbackNet(t), fetched: map[string]int{}, asked: map[string]int{}, ports: map[int]bool{}}
	wasS, wasM := ssdpSweep, mdnsSweep
	t.Cleanup(func() { ssdpSweep, mdnsSweep = wasS, wasM })
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(labA)})
	if err != nil {
		t.Fatal(err)
	}
	l.port = c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	ssdpSweep = quick(l.port)
	ssdpSweep.packets = nil
	mdnsSweep = quick(l.port)
	mdnsSweep.packets = nil
	return l
}

// description serves a description at ip, with this name and device id: its address.
func (l *lab) description(ip, name, id string) string {
	l.t.Helper()
	ln, err := net.Listen("tcp4", ip+":0")
	if err != nil {
		l.t.Skip(err)
	}
	page := "<root><device><friendlyName>" + name + "</friendlyName><UDN>" + id + "</UDN>" +
		"<serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType></device></root>"
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		l.fetched[ip+r.URL.Path]++
		l.mu.Unlock()
		fmt.Fprint(w, page)
	})}
	go s.Serve(ln)
	l.t.Cleanup(func() { s.Close() })
	return "http://" + ln.Addr().String() + "/" + strings.TrimPrefix(id, "uuid:")
}

// sockets are SSDP sockets at each of ips, on the lab's port: each request that comes to one is
// answered with answer, from the socket of the address from gives for the one asked ("" for
// none: no answer).
func (l *lab) sockets(answer string, from func(asked string) string, ips ...string) {
	l.t.Helper()
	l.socketsByPort(answer, func(asked string, _ int) string { return from(asked) }, ips...)
}

func (l *lab) socketsByPort(answer string, from func(asked string, port int) string, ips ...string) {
	l.t.Helper()
	l.socketsReply(func([]byte) string { return answer }, from, ips...)
}

func (l *lab) socketsReply(answer func([]byte) string, from func(asked string, port int) string, ips ...string) {
	l.t.Helper()
	conns := map[string]*net.UDPConn{}
	for _, ip := range ips {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(ip), Port: l.port})
		if err != nil {
			l.t.Skip(err)
		}
		conns[ip] = c
	}
	var wg sync.WaitGroup
	for ip, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 2048)
			for {
				n, to, err := c.ReadFromUDP(buf)
				if err != nil {
					return
				}
				l.mu.Lock()
				l.asked[ip]++
				if bytes.HasPrefix(buf[:n], []byte("M-SEARCH ")) {
					l.ports[to.Port] = true
				}
				l.mu.Unlock()
				if out := conns[from(ip, to.Port)]; out != nil {
					if reply := answer(buf[:n]); reply != "" {
						out.WriteToUDP([]byte(reply), to)
					}
				}
			}
		}()
	}
	l.t.Cleanup(func() {
		for _, c := range conns {
			c.Close()
		}
		wg.Wait()
	})
}

// listening counts what comes to ip on the lab's port, and answers nothing.
func (l *lab) listening(ip string) {
	l.t.Helper()
	l.sockets("", func(string) string { return "" }, ip)
}

func answer(location, id string) string {
	return "HTTP/1.1 200 OK\r\nLOCATION: " + location + "\r\nST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n" +
		"USN: " + id + "::urn:schemas-upnp-org:device:MediaRenderer:1\r\n\r\n"
}

func (l *lab) find() []string {
	l.t.Helper()
	got, _, err := Find(context.Background(), []Network{l.n})
	if err != nil {
		l.t.Fatal(err)
	}
	var found []string
	for _, d := range got {
		found = append(found, d.IP+" "+d.Kind+" "+d.Name)
	}
	return found
}

func (l *lab) counts() (fetched, asked map[string]int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return maps.Clone(l.fetched), maps.Clone(l.asked)
}

func always(ip string) func(string) string { return func(string) string { return ip } }
func itself(asked string) string           { return asked }

// The initial search can be answered from either address. A direct confirmation
// to the description's address must be answered from that address itself.
func initially(from func(string) string) func(string, int) string {
	casting := CastingPort()
	return func(asked string, port int) string {
		if port == casting {
			return from(asked)
		}
		return asked
	}
}

func TestATVWithTwoAddresses(t *testing.T) {
	for _, c := range []struct {
		name      string
		desc      string                    // the description's address
		from      func(asked string) string // the address answers leave from
		listensAt []string
	}{
		{"described at a, answering from a", labA, always(labA), []string{labA, labB}},
		{"described at a, answering from b", labA, always(labB), []string{labA, labB}},
		{"described at b, answering from a", labB, always(labA), []string{labA, labB}},
		{"described at b, answering from b", labB, always(labB), []string{labA, labB}},
		{"described at a, each address answering for itself", labA, itself, []string{labA, labB}},
		{"described at b, each address answering for itself", labB, itself, []string{labA, labB}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t)
			at := l.description(c.desc, "Two", "uuid:two")
			l.sockets(answer(at, "uuid:two"), c.from, c.listensAt...)
			if got, want := l.find(), []string{c.desc + " dlna Two"}; !reflect.DeepEqual(got, want) {
				t.Errorf("found %q, want %q", got, want)
			}
		})
	}
}

func TestAddressConfirmationUsesItsOwnSocket(t *testing.T) {
	l := newLab(t)
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(labOwn)})
	if err != nil {
		t.Fatal(err)
	}
	casting := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	t.Setenv("DLNA_PORT", strconv.Itoa(casting))

	at := l.description(labB, "Two", "uuid:two")
	l.sockets(answer(at, "uuid:two"), always(labA), labA, labB)
	if got, want := l.find(), []string{labB + " dlna Two"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("found %q, want %q", got, want)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.ports[casting] || len(l.ports) != 2 {
		t.Errorf("request source ports = %v, want casting port %d and a fresh confirmation port", l.ports, casting)
	}
}

func TestRogueCannotChangeConfirmedDevicesKind(t *testing.T) {
	for _, target := range searchTargets[1:] {
		t.Run(target, func(t *testing.T) {
			l := newLab(t)
			at := l.description(labOther, "Other", "uuid:other")
			rogue := strings.ReplaceAll(answer(at, "uuid:other"), searchTargets[0], target)
			l.sockets(rogue, itself, labA)
			l.sockets(answer(at, "uuid:other"), itself, labOther)
			if got, want := l.find(), []string{labOther + " dlna Other"}; !reflect.DeepEqual(got, want) {
				t.Errorf("found %q, want %q", got, want)
			}
		})
	}
}

func TestClaimantConfirmationStillRequiresDescriptionUDN(t *testing.T) {
	l := newLab(t)
	at := l.description(labOther, "Other", "uuid:actual")
	// The target receives Beam's confirmation request, but only the original
	// address sends a response, including to the fresh confirmation socket.
	l.sockets(answer(at, "uuid:other"), always(labA), labA, labOther)
	got := l.find()
	fetched, asked := l.counts()
	if len(got) != 0 || fetched[labOther+"/actual"] != 1 || asked[labOther] == 0 {
		t.Errorf("found %q, fetched %v, asked %v", got, fetched, asked)
	}
}

func TestRogueCannotClassifyADeviceThatOnlyConfirms(t *testing.T) {
	l := newLab(t)
	at := l.description(labOther, "Other", "uuid:other")
	rogue := strings.ReplaceAll(answer(at, "uuid:other"), searchTargets[0], searchTargets[1])
	l.sockets(rogue, itself, labA)
	l.socketsByPort(answer(at, "uuid:other"), initially(always("")), labOther)
	if got, want := l.find(), []string{labOther + " dlna Other"}; !reflect.DeepEqual(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
}

func TestConfirmationCollectsAllOfTheTargetsOwnTypes(t *testing.T) {
	l := newLab(t)
	at := l.description(labB, "Two", "uuid:two")
	plain := answer(at, "uuid:two")
	l.sockets(plain, itself, labA)
	// The target answers its AVTransport search first, then its webOS search.
	// It did not answer the initial discovery, so both packets are needed.
	l.socketsReply(func(request []byte) string {
		if bytes.Contains(request, []byte(searchTargets[0])) {
			return plain
		}
		if bytes.Contains(request, []byte(searchTargets[1])) {
			return strings.ReplaceAll(strings.ReplaceAll(plain, searchTargets[0], searchTargets[1]), "uuid:two", "uuid:second-screen")
		}
		return ""
	}, initially(always("")), labB)
	if got, want := l.find(), []string{labB + " lg Two"}; !reflect.DeepEqual(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
}

func TestConfirmationStopsAfterAllCandidatesAnswer(t *testing.T) {
	for _, tc := range []struct {
		name string
		drop int
	}{
		{"first round", 0},
		{"a later round", len(searchTargets)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t)
			ssdpSweep.wait = 4 * time.Second
			ssdpSweep.every = 200 * time.Millisecond
			at := l.description(labB, "Two", "uuid:two")
			// The responder can miss an entire round on a loaded runner.
			// Withhold those replies deterministically, then answer normally.
			remaining := tc.drop
			l.socketsReply(func([]byte) string {
				if remaining > 0 {
					remaining--
					return ""
				}
				return answer(at, "uuid:two")
			}, func(ip string, _ int) string { return ip }, labB)
			m := &moving{n: l.n, from: netip.MustParseAddr(labA), at: netip.MustParseAddr(labB), h: &heard{id: "uuid:two", location: at}}
			start := time.Now()
			confirm(context.Background(), []*moving{m})
			if elapsed := time.Since(start); elapsed >= 3*time.Second {
				t.Errorf("confirmation took %s after all answered", elapsed)
			}
			if !m.sure || m.confirmed == nil || m.confirmed.id != "uuid:two" {
				t.Fatal("confirmation returned without the matching candidate reply")
			}
		})
	}
}

func TestRelocateKeepsConfirmedDevicesOwnAnswer(t *testing.T) {
	l := newLab(t)
	at := l.description(labOther, "Other", "uuid:other")
	rogue := strings.ReplaceAll(answer(at, "uuid:other"), searchTargets[0], searchTargets[1])
	rogue = strings.Replace(rogue, "\r\n\r\n", "\r\nSERVER: untrusted webos\r\n\r\n", 1)
	l.sockets(rogue, itself, labA)
	l.sockets(answer(at, "uuid:other"), itself, labOther)
	said, err := ssdp(context.Background(), []Network{l.n}, func() { t.Error("casting port taken") })
	if err != nil {
		t.Fatal(err)
	}
	a, b := netip.MustParseAddr(labA), netip.MustParseAddr(labOther)
	if said[a] == nil || said[b] == nil {
		t.Fatalf("both fixtures must answer the initial search: %v", said)
	}
	original := *said[b]
	relocate(context.Background(), []Network{l.n}, said)
	if _, ok := said[a]; ok || said[b] == nil || *said[b] != original {
		t.Errorf("relocation changed the target answer: original %+v, got %+v; duplicate remains: %v", original, said[b], ok)
	}
}

func TestATVWithTwoAddressesIsntTakenAtItsWord(t *testing.T) {
	t.Run("another device's address, which says it's another", func(t *testing.T) {
		l := newLab(t)
		own := l.description(labOther, "Other", "uuid:other")
		claimed := strings.Replace(own, "/other", "/two", 1) // a path it would serve too
		l.sockets(answer(claimed, "uuid:two"), itself, labA)
		l.sockets(answer(own, "uuid:other"), itself, labOther)
		got := l.find()
		fetched, asked := l.counts()
		if !reflect.DeepEqual(got, []string{labOther + " dlna Other"}) || fetched[labOther+"/two"] != 0 || asked[labOther] == 0 {
			t.Errorf("found %q, fetched %v, asked %v", got, fetched, asked)
		}
	})
	t.Run("another device's address, which doesn't answer", func(t *testing.T) {
		l := newLab(t)
		claimed := l.description(labOther, "Two", "uuid:two") // as if it were
		l.listening(labOther)
		l.sockets(answer(claimed, "uuid:two"), itself, labA)
		got := l.find()
		if fetched, asked := l.counts(); len(got) != 0 || len(fetched) != 0 || asked[labOther] == 0 {
			t.Errorf("found %q, fetched %v, asked %v", got, fetched, asked)
		}
	})
	t.Run("a description that says it's another device", func(t *testing.T) {
		l := newLab(t)
		at := l.description(labB, "Other", "uuid:other")
		at = strings.Replace(at, "/other", "/two", 1)
		l.sockets(answer(at, "uuid:two"), always(labA), labA, labB)
		got := l.find()
		if fetched, _ := l.counts(); len(got) != 0 || fetched[labB+"/two"] != 1 {
			t.Errorf("found %q, fetched %v", got, fetched)
		}
	})
	for _, c := range []struct{ name, ip string }{{"off the network", labAway}, {"this computer's own", labOwn}} {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t)
			claimed := l.description(c.ip, "Two", "uuid:two")
			l.listening(c.ip)
			l.sockets(answer(claimed, "uuid:two"), itself, labA)
			got := l.find()
			if fetched, asked := l.counts(); len(got) != 0 || len(fetched) != 0 || asked[c.ip] != 0 {
				t.Errorf("found %q, fetched %v, asked %v", got, fetched, asked)
			}
		})
	}
	t.Run("its description's address never answering", func(t *testing.T) {
		l := newLab(t)
		at := l.description(labA, "Two", "uuid:two")
		l.listening(labA)
		l.sockets(answer(at, "uuid:two"), itself, labB)
		got := l.find()
		if fetched, asked := l.counts(); len(got) != 0 || len(fetched) != 0 || asked[labA] == 0 {
			t.Errorf("found %q, fetched %v, asked %v", got, fetched, asked)
		}
	})
	t.Run("a link by a name, or an address written otherwise", func(t *testing.T) {
		for _, host := range []string{"localhost", "127.077.0.3", "[::ffff:127.77.0.3]", "2135752707"} {
			l := newLab(t)
			at := l.description(labB, "Two", "uuid:two")
			at = strings.Replace(at, labB, host, 1)
			l.sockets(answer(at, "uuid:two"), always(labA), labA, labB)
			got := l.find()
			if fetched, _ := l.counts(); len(got) != 0 || len(fetched) != 0 {
				t.Errorf("%s: found %q, fetched %v", host, got, fetched)
			}
		}
	})
}

func TestHeardKeepsTheIDOfTheLocationItKeeps(t *testing.T) {
	var h heard
	h.add([]byte("LOCATION: http://a/other\r\nST: x:Other:1\r\nUSN: uuid:sub::x:Other:1\r\n"))
	h.add([]byte("LOCATION: http://a/right\r\nST: x:MediaRenderer:1\r\nusn:uuid:root::x:MediaRenderer:1\r\n"))
	h.add([]byte("LOCATION: http://a/later\r\nST: y\r\nUSN: uuid:later\r\n"))
	if h.location != "http://a/right" || h.id != "uuid:root" {
		t.Errorf("%+v", h)
	}
	if got := deviceID([]byte("USN: uuid:Bare\r\n")); got != "uuid:Bare" {
		t.Errorf("a USN with no type: %q", got)
	}
}

func TestUDNs(t *testing.T) {
	xml := "<root><device><UDN> uuid:root </UDN><deviceList><device><UDN>uuid:sub</UDN></device></deviceList></device></root>"
	if got := udns(xml); !reflect.DeepEqual(got, []string{"uuid:root", "uuid:sub"}) {
		t.Errorf("%q", got)
	}
}

// Setup says that this may be a guest network only when nothing at all answered: something that's
// no TV shows that this computer reaches others here (#758).
func TestWhetherAnythingAnswered(t *testing.T) {
	for _, tc := range []struct {
		name, ip string // what answers, "" for nothing
		want     bool
	}{{"nothing", "", false}, {"no TV", labB, true}} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t)
			was := knock
			t.Cleanup(func() { knock = was })
			knock = func(context.Context, string, string) (net.Conn, error) { return nil, errOff }
			if tc.ip != "" {
				l.sockets("HTTP/1.1 200 OK\r\nST: upnp:rootdevice\r\nSERVER: a printer\r\n\r\n", itself, tc.ip)
			}
			found, short, err := Find(context.Background(), []Network{l.n})
			if err != nil || len(found) != 0 || short.Answered != tc.want {
				t.Errorf("found %+v, answered %v, %v", found, short.Answered, err)
			}
		})
	}
}
