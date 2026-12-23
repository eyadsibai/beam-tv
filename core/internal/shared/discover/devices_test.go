package discover

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var loopback = netip.MustParseAddr("127.0.0.1")

func TestSearchRequest(t *testing.T) {
	const want = "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: x\r\n\r\n"
	if got := string(searchRequest("x")); got != want {
		t.Errorf("%q", got)
	}
	if ssdpSweep.ttl != 2 || ssdpSweep.rounds < 3 || mdnsSweep.ttl != 1 || mdnsSweep.rounds < 3 {
		t.Error(ssdpSweep, mdnsSweep)
	}
}

func TestHeard(t *testing.T) {
	const right, other = "LOCATION: http://a/right\r\nST: x:MediaRenderer:1\r\n", "location:http://a/other\r\nST: x:Other:1\r\n"
	for _, c := range []struct {
		answers []string
		want    heard
	}{
		{[]string{right, other}, heard{location: "http://a/right"}},
		{[]string{other, right}, heard{location: "http://a/right"}}, // the renderer's, whichever comes first
		{[]string{other, "LOCATION: http://a/later\r\nST: y\r\n"}, heard{location: "http://a/other"}},
		{[]string{"HTTP/1.1 200 OK\r\nServer:  WebOS/4.1 \xffUPnP/1.0 \r\n", "ST: y\r\n"}, heard{server: "webos/4.1 upnp/1.0"}},
		{[]string{"st: urn:LGE-com:service:WebOS-second-screen:1\r\n", "ST: y\r\n"}, heard{webOS: true}},
		{[]string{"ST: urn:samsung.com:device:RemoteControlReceiver:1", "ST: urn:schemas-denon-com:device:ACT-Denon:1"},
			heard{samsung: true, act: true}},
		{[]string{"", "X-LOCATION: http://a\r\nlocation: \r\n"}, heard{}},
	} {
		var h heard
		for _, a := range c.answers {
			h.add([]byte(a))
		}
		if h != c.want {
			t.Errorf("%q: %+v", c.answers, h)
		}
	}
}

func TestCastingPort(t *testing.T) {
	for set, want := range map[string]int{"": 8765, "8799": 8799, "x": 8765, "0": 8765, "65536": 8765} {
		t.Setenv("DLNA_PORT", set)
		if got := CastingPort(); got != want {
			t.Errorf("%q: %d", set, got)
		}
	}
}

// onAPort is a sweep that asks from a port of its own, which was free a moment ago.
func onAPort(t *testing.T, n Network, port int) sweep {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: n.Own.AsSlice()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := quick(port, "a")
	s.port = c.LocalAddr().(*net.UDPAddr).Port
	return s
}

func TestASweepFromOnePort(t *testing.T) {
	n := loopbackNet(t)
	var mu sync.Mutex
	from := map[int]bool{}
	answer := device(t, "127.77.0.3", 0, func(int, []byte) []string { return []string{"!"} })
	// The other device notes the port it was asked from; quick's many sockets share one
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 77, 0, 4), Port: answer})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 16)
		for {
			_, a, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			mu.Lock()
			from[a.Port] = true
			mu.Unlock()
		}
	}()
	run := func(s sweep) int {
		got := 0
		if err := s.run(context.Background(), []Network{n}, func(netip.Addr, []byte) { got++ }); err != nil {
			t.Error(err)
		}
		return got
	}
	asked := func() map[int]bool {
		mu.Lock()
		defer mu.Unlock()
		was := from
		from = map[int]bool{}
		return was
	}
	s := onAPort(t, n, answer)
	taken := 0
	s.taken = func() { taken++ }
	if got := run(s); got != 3 {
		t.Error("answers:", got)
	}
	if ports := asked(); !reflect.DeepEqual(ports, map[int]bool{s.port: true}) || taken != 0 {
		t.Errorf("asked from %v, not %d; taken: %d", ports, s.port, taken)
	}
	// Another search is at it: this one asks from elsewhere, and neither gets the other's answers
	hold, err := s.claim(context.Background(), n)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	if _, err := s.claim(context.Background(), n); err == nil {
		t.Error("two searches have the port")
	}
	if got := run(s); got != 3 {
		t.Error("answers with the port taken:", got)
	}
	if ports := asked(); ports[s.port] || len(ports) == 0 || taken != 1 {
		t.Errorf("asked from %v, with %d taken (%d)", ports, s.port, taken)
	}
	s.port = 0 // none of its own: nobody has taken it
	if got := run(s); got != 3 || taken != 1 {
		t.Errorf("with no port of its own: %d answers, taken: %d", got, taken)
	}
	c.Close()
	<-done
}

func TestTheTTLOfSSDP(t *testing.T) {
	n := loopbackNet(t)
	s := onAPort(t, n, 9)
	s.ttl = ssdpSweep.ttl
	c, err := s.claim(context.Background(), n)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rc, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	rc.Control(func(fd uintptr) {
		if ttl, err := syscall.GetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_TTL); ttl != 2 || err != nil {
			t.Error("TTL", ttl, err)
		}
	})
}

// Only what's at the device that answered is read, over HTTP, and no more of it than the limit.
func TestAsk(t *testing.T) {
	big := strings.Repeat("x", maxDescription+1000)
	hits := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/d.xml", func(w http.ResponseWriter, r *http.Request) {
		if hits++; r.Header.Get("Accept-Encoding") != "" { // a compressed one could grow without end
			t.Error(r.Header)
		}
		fmt.Fprint(w, "here")
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, big) })
	mux.HandleFunc("/error", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500); fmt.Fprint(w, "here") })
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/d.xml", http.StatusFound) })
	s := httptest.NewServer(mux)
	defer s.Close()
	tls := httptest.NewTLSServer(mux)
	defer tls.Close()
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	ctx := context.Background()
	if got := string(ask(ctx, s.URL+"/d.xml", loopback)); got != "here" || hits != 1 {
		t.Errorf("%q, %d", got, hits)
	}
	if got := len(ask(ctx, s.URL+"/big", loopback)); got != maxDescription {
		t.Error(got)
	}
	for _, link := range []string{
		s.URL + "/moved", s.URL + "/error", s.URL + "/none", tls.URL + "/d.xml",
		"http://localhost:" + port + "/d.xml", "http://127.0.0.1@localhost:" + port + "/d.xml", "http://127.1:" + port + "/d.xml",
		"file://127.0.0.1/etc/hostname", "file:///etc/hostname", "ftp://127.0.0.1:" + port + "/d.xml", "//127.0.0.1:" + port + "/d.xml",
		"not a link", "http://127.0.0.1:x/d.xml", "",
	} {
		if got := ask(ctx, link, loopback); got != nil {
			t.Errorf("%s: %q", link, got)
		}
	}
	if hits != 1 {
		t.Error("fetched", hits, "times")
	}
	// Not asked at all: another scheme, and, when Off, what's past loopback
	was := asker.Transport
	defer func() { asker.Transport = was }()
	asker.Transport = refused{t}
	ask(ctx, tls.URL+"/d.xml", loopback)
	ask(ctx, "file://127.0.0.1/etc/hostname", loopback)
	ask(ctx, "http://192.0.2.5/d.xml", netip.MustParseAddr("192.0.2.5"))
}

// Go never asks a proxy for loopback, so these are read, not tried.
func TestAskerGoesStraightAndGivesUp(t *testing.T) {
	if asker.Transport.(*http.Transport).Proxy != nil || asker.Timeout != 5*time.Second {
		t.Error("a proxy, or", asker.Timeout)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "here")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer s.Close()
	defer func(was time.Duration) { asker.Timeout = was }(asker.Timeout)
	asker.Timeout = 200 * time.Millisecond
	start := time.Now()
	got := string(ask(context.Background(), s.URL, loopback))
	if d := time.Since(start); got != "here" || d > 3*time.Second {
		t.Errorf("%q after %v", got, d)
	}
}

// What Python's http.client let pass, net/http doesn't.
func TestAskWithOddHeaders(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	answers := make(chan string, 1)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			http.ReadRequest(bufio.NewReader(c))
			fmt.Fprint(c, <-answers)
			c.Close()
		}
	}()
	long := strings.Repeat("x", maxHead)
	for _, c := range []struct{ answer, want string }{
		{"HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\nhere it ends", "here"},
		{"HTTP/1.1 200 OK\r\nContent-Length: 99\r\n\r\nhere", "here"},
		{"HTTP/1.1 200 OK\r\nContent-Length: 4\r\nContent-Length: 9\r\n\r\nhere", "here"},
		{"HTTP/1.1 200 OK\r\nContent-Length: 99999999999999999999\r\n\r\nhere", "here"},
		{"HTTP/1.1 200 OK\r\nContent-Length: x\r\nno colon\r\na b: \x01\r\n: y\r\n\r\nhere", "here"},
		{"HTTP/1.1 200\nServer: z\n\nhere", "here"},
		{"HTTP/1.1 200 OK\r\nTransfer-Encoding: Chunked\r\nContent-Length: 1\r\n\r\n4\r\nhere\r\n0\r\n\r\n", "here"},
		{"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n4\r\nhere\r\nzz", "here"},
		{"HTTP/1.1 200 OK\r\nTransfer-Encoding: what\r\n\r\nhere", "here"},
		{"HTTP/1.1 404 Not Found\r\n\r\nhere", ""},
		{"HTTP/1.1 200 OK\r\nA: " + long + "\r\n\r\nhere", ""},
		{"HTTP/1.1 200 OK\r\n" + strings.Repeat("A: b\r\n", maxHead/6) + "\r\nhere", ""},
		{"here\r\n\r\nhere", ""}, {"", ""},
	} {
		answers <- c.answer
		if got := string(ask(context.Background(), "http://"+l.Addr().String(), loopback)); got != c.want {
			t.Errorf("%.80q: %q", c.answer, got)
		}
	}
}

// refused is a transport for what mustn't be asked.
type refused struct{ t *testing.T }

func (r refused) RoundTrip(req *http.Request) (*http.Response, error) {
	r.t.Errorf("asked %s", req.URL)
	return nil, errOff
}

// TestNoKnockWhenOff: past loopback no port is tried.
func TestNoKnockWhenOff(t *testing.T) {
	was := knock
	defer func() { knock = was }()
	var mu sync.Mutex
	tried := map[string]bool{}
	knock = func(_ context.Context, _, addr string) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		tried[addr] = true
		return nil, errOff
	}
	away := network("192.0.2.1", "192.0.2.0/29")
	if got := openPorts(context.Background(), []Network{away}, 1, 2); len(got) != 0 || len(tried) != 0 {
		t.Error(got, tried)
	}
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	if openPorts(context.Background(), []Network{away}, 1, 2); len(tried) != 2*5 || tried["192.0.2.1:1"] {
		t.Error(tried)
	}
}

// TestMoreThanAHomeHas: only so many devices' answers are kept.
func TestMoreThanAHomeHas(t *testing.T) {
	n := loopbackNet(t)
	was, most := ssdpSweep, maxAnswers
	defer func() { ssdpSweep, maxAnswers = was, most }()
	port := 0
	for _, ip := range []string{"127.77.0.2", "127.77.0.3", "127.77.0.4"} {
		port = device(t, ip, port, func(int, []byte) []string { return []string{"ST: x\r\n"} })
	}
	ssdpSweep = quick(port)
	for _, most := range []int{2, 3} {
		maxAnswers = most
		if got, err := ssdp(context.Background(), []Network{n}, nil); len(got) != most || err != nil {
			t.Error(most, got, err)
		}
	}
}

// TestKnocks: in the sweeps' batches, each port of each address once, none of a batch begun so
// late that the system still has its addresses when the next one starts.
func TestKnocks(t *testing.T) {
	n := network("127.77.0.1", "127.77.0.0/28")
	wasAt, wasEvery, was := askedAtOnce, batchEvery, knock
	defer func() { askedAtOnce, batchEvery, knock = wasAt, wasEvery, was }()
	askedAtOnce, batchEvery = 4, 200*time.Millisecond
	var mu sync.Mutex
	tried := map[string]time.Duration{}
	start := time.Now()
	knock = func(_ context.Context, _, addr string) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		if _, twice := tried[addr]; twice {
			t.Error(addr, "twice")
		}
		tried[addr] = time.Since(start)
		return nil, errOff
	}
	openPorts(context.Background(), []Network{n}, 1, 2)
	want, _ := batches([]Network{n})
	if len(want) != 2 || len(tried) != 2*2*4 {
		t.Fatal(len(want), tried)
	}
	for b, batch := range want {
		for _, h := range batch {
			for _, port := range []string{":1", ":2"} {
				if at, ok := tried[h.addr.String()+port]; !ok || at < time.Duration(b)*batchEvery || b == 0 && at > batchEvery {
					t.Errorf("batch %d: %s%s at %v, %v", b, h.addr, port, at, ok)
				}
			}
		}
	}
	// A whole batch begins well within knockFor, and may all be waiting at once
	if d := time.Duration(4*wasAt/knockBurst) * knockPause; d > knockFor*4/5 || knockFor+3*time.Second > wasEvery {
		t.Error(d)
	}
	if n := knocksAtOnce(4); n < 1 || n > 4*askedAtOnce {
		t.Error(n)
	}
	// Once it's stopped, the next batch isn't begun
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	clear(tried)
	knock = func(ctx context.Context, _, _ string) (net.Conn, error) {
		mu.Lock()
		tried[fmt.Sprint(len(tried))] = time.Since(start)
		mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
		return nil, errOff
	}
	time.AfterFunc(100*time.Millisecond, stop)
	openPorts(ctx, []Network{n}, 1, 2)
	if len(tried) != 2*4 {
		t.Error("after it was stopped:", tried)
	}
	// A knock that would come too late before another batch isn't tried; with no other it is
	defer func(d time.Duration) { knockFor = d }(knockFor)
	knockFor = -1
	for at, want := range map[int]int{4: 0, 13: 2 * 13} {
		clear(tried)
		askedAtOnce = at
		if openPorts(context.Background(), []Network{n}, 1, 2); len(tried) != want {
			t.Errorf("%d at once: %d tried", at, len(tried))
		}
	}
}

func TestDescribe(t *testing.T) {
	const avr = "<deviceType>urn:schemas-denon-com:device:ACT-Denon:1</deviceType>"
	const yamaha = "<yamaha:X_yxcControlURL>\n/YamahaExtendedControl/v1/ </yamaha:X_yxcControlURL>"
	for _, c := range []struct {
		xml  string
		want description
	}{
		{"<friendlyName>[LG] webOS TV OLED83</friendlyName><manufacturer>LG Electronics.</manufacturer><modelName>LG TV</modelName>" +
			"<serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType>",
			description{name: "LG webOS TV OLED83", maker: "LG Electronics.", model: "LG TV", plays: true}},
		{"<friendlyName>192.168.8.2 - Sonos Arc - RINCON_X</friendlyName><roomName>Living Room</roomName>", description{name: "Living Room"}},
		{"<friendlyName>Tom &amp; Jerry&#39;s &lt;Den&gt; TV</friendlyName><modelName>X&lt;1&gt;</modelName>",
			description{name: "Tom & Jerry's <Den> TV", model: "X<1>"}},
		{"<friendlyName>Living\x1b]0;pwned\a Room&#27;[2J</friendlyName><manufacturer>Evil\rCo\x00\xff</manufacturer>",
			description{name: "Living]0;pwned Room[2J", maker: "Evil Co"}},
		{"<modelName> </modelName><modelDescription>A TV</modelDescription>", description{model: "A TV"}},
		{avr, description{heos: true}},
		{yamaha, description{musicCast: true}},
		{"<yamaha:X_yxcControlURL>/Other/v1/</yamaha:X_yxcControlURL>", description{}},
		{"<friendlyName>never closed", description{}},
		{"", description{}},
	} {
		if got := describe([]byte(c.xml)); got != c.want {
			t.Errorf("%q: %+v", c.xml, got)
		}
	}
}

func TestSamsungInfo(t *testing.T) {
	for body, want := range map[string]string{
		`{"device": {"name": "Samsung\u001b[2J Q60", "modelName": "QE55"}}`: "Samsung[2J Q60/QE55/true",
		`{"device": {"name": 5}}`: "5//true", `{}`: "//true",
		`[]`: "//false", `"text"`: "//false", `3`: "//false", `null`: "//false", `{"device": "x"}`: "//false", `{"device": null}`: "//false",
		strings.Repeat("[", 100000) + strings.Repeat("]", 100000): "//false", "": "//false",
	} {
		name, model, ok := samsungInfo([]byte(body))
		if got := fmt.Sprintf("%s/%s/%v", name, model, ok); got != want {
			t.Errorf("%.40s: %s", body, got)
		}
	}
}

func TestKindOf(t *testing.T) {
	screen, sound := &Cast{Name: "TV", Video: true}, &Cast{Name: "Home"}
	plays := func(maker string) description { return description{maker: maker, plays: true} }
	ports := func(p ...int) map[int]bool {
		m := map[int]bool{}
		for _, p := range p {
			m[p] = true
		}
		return m
	}
	for _, c := range []struct {
		want string
		h    heard
		open map[int]bool
		d    description
		c    *Cast
	}{
		{want: "lg", h: heard{webOS: true}},
		{want: "lg", h: heard{webOS: true}, open: ports(3001), c: screen},
		{want: "lg", open: ports(3001)}, // its remote's port only
		{want: "lg", open: ports(3001), c: screen},
		{want: "lg", open: ports(3001), d: plays("LGE")},
		{want: "lg", open: ports(3001), d: plays(""), h: heard{server: "webos/4.1.0 upnp/1.0"}},
		{want: "lg", d: plays("LG Electronics")},
		{want: "", d: description{maker: "LG Electronics"}}, // a fridge, say
		{want: "chromecast", open: ports(3001), d: plays("VIZIO"), c: screen},
		{want: "dlna", open: ports(3001), d: plays("VIZIO")},
		{want: "samsung", open: ports(8001)},
		{want: "samsung", h: heard{samsung: true}},
		{want: "samsung", d: description{maker: "Samsung Electronics"}},
		{want: "androidtv", open: ports(6466)},
		{want: "androidtv", open: ports(6466), d: plays("Sony"), c: screen},
		{want: "heos", h: heard{act: true}, d: plays("Denon")},
		{want: "heos", d: description{maker: "Marantz", heos: true}},
		{want: "musiccast", d: description{maker: "Yamaha Corporation", plays: true, musicCast: true}},
		{want: "dlna", d: plays("Yamaha Corporation")},
		{want: "sonos", d: plays("Sonos, Inc.")},
		{want: "chromecast", c: screen},
		{want: "chromecast", d: plays("VIZIO"), c: screen},
		{want: "", c: sound},
		{want: "dlna", d: plays("Sony"), c: sound},
		{want: "", d: description{maker: "HP"}},
	} {
		if got := kindOf(&c.h, c.open, c.d, c.c); got != c.want {
			t.Errorf("%+v %v %+v %+v: %q, want %q", c.h, c.open, c.d, c.c, got, c.want)
		}
	}
}

func TestDeviceOf(t *testing.T) {
	cast := &Cast{ID: "id", Name: "Den", Model: "Chromecast", Video: true}
	for _, c := range []struct {
		kind string
		d    description
		c    *Cast
		want Device
	}{
		{"lg", description{model: "M"}, nil, Device{Name: "LG webOS TV", Maker: "LG", Model: "M", CanCast: true, CanControl: true}},
		{"lg", description{}, cast, Device{Name: "Den", Model: "Chromecast", CanCast: true, CanControl: true}},
		{"samsung", description{name: "N", maker: "S"}, nil, Device{Name: "N", Maker: "S", CanCast: true, CanControl: true}},
		{"androidtv", description{}, nil, Device{Name: "Android/Google TV", CanControl: true}},
		{"androidtv", description{name: "Bravia", maker: "Sony"}, cast, Device{Name: "Bravia", Maker: "Sony", CanCast: true, CanControl: true, Cast: "id"}},
		{"chromecast", description{name: "Bravia", maker: "Sony", plays: true}, cast,
			Device{Name: "Den", Maker: "Sony", Model: "Chromecast", CanCast: true, Cast: "id"}},
		{"chromecast", description{name: "Living"}, &Cast{Video: true}, Device{Name: "Living", Maker: "Google", CanCast: true, Cast: "yes"}},
		{"dlna", description{name: "B", plays: true}, &Cast{ID: "id", Name: "Home"}, Device{Name: "B", CanCast: true}},
		{"sonos", description{name: "Arc"}, nil, Device{Name: "Arc"}},
	} {
		c.want.IP, c.want.Kind = "127.0.0.1", c.kind
		if got := deviceOf(loopback, c.kind, c.d, c.c); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %+v:\n got %+v\nwant %+v", c.kind, c.d, got, c.want)
		}
	}
}

// Find on a network of loopback addresses, with devices that show themselves in three ways.
func TestFind(t *testing.T) {
	n := loopbackNet(t)
	wasS, wasM := ssdpSweep, mdnsSweep
	defer func() { ssdpSweep, mdnsSweep = wasS, wasM }()
	serve := func(ip string, port int, page string) string {
		l, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", ip, port))
		if err != nil {
			t.Skip(err)
		}
		s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, page) })}
		go s.Serve(l)
		t.Cleanup(func() { s.Close() })
		return "http://" + l.Addr().String() + "/"
	}
	sonos := serve("127.77.0.2", 0, "<friendlyName>Arc</friendlyName><manufacturer>Sonos</manufacturer>")
	info, _ := json.Marshal(map[string]any{"device": map[string]string{"name": "Kitchen", "modelName": "Q60"}})
	serve("127.77.0.5", samsungPort, string(info))
	serve("127.77.0.1", lgPort, "") // this computer's own
	hear := device(t, "127.77.0.2", 0, func(int, []byte) []string { return []string{"LOCATION: " + sonos + "\r\n"} })
	ssdpSweep = quick(hear)
	ssdpSweep.packets = nil
	cast := ""
	for _, a := range corpus(t) {
		if a.What == "a Chromecast" {
			cast = string(a.data(t))
		}
	}
	mdnsSweep = quick(device(t, "127.77.0.3", 0, func(int, []byte) []string { return []string{cast} }))
	mdnsSweep.packets = nil
	n.Link = netip.MustParsePrefix("127.77.0.0/20") // too large: only what's around its own is asked
	got, short, err := Find(context.Background(), []Network{n})
	if err != nil {
		t.Fatal(err)
	}
	if short.Outside != 4094-6 || short.Unasked != 0 {
		t.Errorf("%+v", short)
	}
	var kinds []string
	for _, d := range got {
		kinds = append(kinds, d.IP+" "+d.Kind+" "+d.Name+" "+d.Maker+" "+d.Model)
	}
	want := []string{"127.77.0.5 samsung Kitchen Samsung Q60", "127.77.0.3 chromecast Den TV Google Chromecast", "127.77.0.2 sonos Arc Sonos "}
	if !reflect.DeepEqual(kinds, want) {
		t.Errorf("%q", kinds)
	}
	if got, _, err := Find(context.Background(), nil); got != nil || err != nil {
		t.Error("on no network:", got, err)
	}
	away := network("192.0.2.1", "192.0.2.0/30")
	if got, _, err := Find(context.Background(), []Network{away}); len(got) != 0 || !errors.Is(err, errOff) {
		t.Error("when nothing can be asked:", got, err)
	}
}
