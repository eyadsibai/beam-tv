package caster

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// What a link's server can't have Beam fetch: anything on this computer or the home network,
// unless the link itself is there.

var homeForms = []string{
	"127.0.0.1", "127.9.9.9", "::1", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1", "169.254.169.254", "fe80::1", "fe80::1%eth0",
	"fd00::1", "fc00::1", "100.64.0.1", "100.100.100.200", "100.127.255.255", "0.0.0.0", "0.1.2.3", "::", "::127.0.0.1", "::192.168.1.1",
	"224.0.0.1", "239.255.255.250", "ff02::1", "255.255.255.255", "240.0.0.1", "fec0::1", "192.0.0.1", "192.0.0.192", "198.18.0.1", "198.19.255.255",
	"::ffff:127.0.0.1", "::ffff:192.168.1.1", "::ffff:0:192.168.1.1", "64:ff9b::127.0.0.1", "64:ff9b::c0a8:101", "64:ff9b:1::c0a8:101",
	"2002:c0a8:101::1", "2002:7f00:1::", "2001:0:4136:e378:8000:63bf:3f57:fefe", "2001:1::1", "4000::1",
}

var webForms = []string{"93.184.216.34", "1.1.1.1", "100.63.255.255", "100.128.0.1", "172.15.0.1", "172.32.0.1", "192.0.1.1", "198.17.0.1", "198.20.0.1",
	"223.255.255.255", "2606:4700::1111", "2a00:1450:4001::1", "::ffff:93.184.216.34", "64:ff9b::5db8:d822", "2002:5db8:d822::1"}

func TestWhatIsAtHome(t *testing.T) {
	for _, a := range homeForms {
		if !homeAddress(netip.MustParseAddr(a)) {
			t.Errorf("%s isn't taken for home", a)
		}
	}
	for _, a := range webForms {
		if homeAddress(netip.MustParseAddr(a)) {
			t.Errorf("%s is taken for home", a)
		}
	}
	// This computer's own, whatever they are
	addrs, err := net.InterfaceAddrs()
	if err != nil || len(addrs) == 0 {
		t.Fatal(addrs, err)
	}
	for _, a := range addrs {
		ip, _ := netip.AddrFromSlice(a.(*net.IPNet).IP)
		if !homeAddress(ip) || !onOurNetwork(plain(ip)) || !onThisComputer(ip) {
			t.Errorf("%s, this computer's own, isn't taken for home", a)
		}
	}
	if onThisComputer(netip.MustParseAddr("93.184.216.34")) {
		t.Error("a web address is taken for this computer")
	}
}

// This computer's public addresses, and its neighbours', are at home as much as private ones.
func TestPublicAddressesAtHome(t *testing.T) {
	was := linkRoutes
	defer func() { ownAddresses, linkRoutes = net.InterfaceAddrs, was }()
	linkRoutes = func() []netip.Prefix { return nil }
	var fail error
	ownAddresses = func() (out []net.Addr, err error) {
		for _, s := range []string{"2600:db8:1:2::10/64", "203.0.114.9/24", "9.9.9.9/8", "2a00::1/32", "::ffff:8.8.8.8/120"} {
			ip, n, _ := net.ParseCIDR(s)
			out = append(out, &net.IPNet{IP: ip, Mask: n.Mask})
		}
		return out, fail
	}
	for a, want := range map[string][2]bool{ // at home, and here
		"2600:db8:1:2::10": {true, true}, "2600:db8:1:2:aa::1": {true, false}, "2600:db8:1:3::10": {false, false},
		"203.0.114.9": {true, true}, "203.0.114.1": {true, false}, "203.0.115.9": {false, false}, "::ffff:203.0.114.1": {true, false},
		"9.9.9.9": {true, true}, "9.1.1.1": {false, false}, "2a00::1": {true, true}, "2a00::2": {false, false}, // too wide to be a home's
		"8.8.8.8": {true, true}, "8.8.8.1": {true, false}, "64:ff9b::203.0.114.1": {true, false},
	} {
		ip := netip.MustParseAddr(a)
		if got := [2]bool{homeAddress(ip), onThisComputer(ip)}; got != want {
			t.Errorf("%s: at home and here %v, want %v", a, got, want)
		}
	}
	// When they can't be told, any address may be one
	fail = errors.New("no addresses")
	if !homeAddress(netip.MustParseAddr("1.1.1.1")) {
		t.Error("the web, with no way to tell")
	}
}

// A home whose router hands out addresses by DHCPv6: this computer's own is a /128, and the
// network it's on is a route to it, which says who the neighbours are.
func TestNeighboursBehindA128(t *testing.T) {
	was := linkRoutes
	defer func() { ownAddresses, linkRoutes = net.InterfaceAddrs, was }()
	ownAddresses = func() ([]net.Addr, error) {
		ip, n, _ := net.ParseCIDR("2600:db8:1:2::10/128")
		return []net.Addr{&net.IPNet{IP: ip, Mask: n.Mask}}, nil
	}
	linkRoutes = func() []netip.Prefix {
		return prefixes("2600:db8:1:2::/64", "2a00::/32") // the second too wide to be a home's
	}
	for a, want := range map[string][2]bool{ // at home, and here
		"2600:db8:1:2::10": {true, true}, "2600:db8:1:2::5": {true, false}, "2600:db8:1:3::5": {false, false}, "2a00::5": {false, false},
	} {
		ip := netip.MustParseAddr(a)
		if got := [2]bool{homeAddress(ip), onThisComputer(ip)}; got != want {
			t.Errorf("%s: at home and here %v, want %v", a, got, want)
		}
	}
}

// Linux's routes, as /proc/net/ipv6_route has them: those on a network of this computer's, not by
// way of a router, nor rejected, nor the loopback's.
func TestTheRoutesOnLinux(t *testing.T) {
	const table = `fd7a115ca1e000000000000000000000 30 00000000000000000000000000000000 00 00000000000000000000000000000000 00000400 00000001 00000000 00000001 tailscale0
26000db8000100020000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001   wlp4s0
26000db8000100030000000000000000 40 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003   wlp4s0
26000db8000100040000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000400 00000001 00000000 00000003   wlp4s0
00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200       lo
26000db8000100050000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00000201   wlp4s0
26000db8000100060000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001       lo
26000db8000100020000000000000010 80 00000000000000000000000000000000 00 00000000000000000000000000000000 00000000 00000004 00000000 80200001   wlp4s0
20000000000000000000000000000000 03 00000000000000000000000000000000 00 00000000000000000000000000000000 00000400 00000001 00000000 00000001      wg0
not a route
26000db800010007000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001   wlp4s0
`
	got := parseRoutes(table)
	want := prefixes("fd7a:115c:a1e0::/48", "2600:db8:1:2::/64", "2000::/3")
	if !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// What a name says of itself, for a proxy to connect to.
func TestWhatLooksAtHome(t *testing.T) {
	for _, h := range append([]string{"localhost", "LOCALHOST.", "x.localhost", "nas", "nas.local", "nas.local.", "box.lan", "x.home.arpa", "a.internal",
		"127.1", "2130706433", "0x7f.1", "0177.0.0.1", "127.0.0.1.", "localhoſt", "１２７.0.0.1", "nas。local", "127.0.0.1..", "nas.local...", "bücher.lan", "a\u2060b c.example", ""}, homeForms...) {
		if !looksAtHome(h) {
			t.Errorf("%q doesn't look at home", h)
		}
	}
	for _, h := range append([]string{"media.example", "a.b.example.", "127.0.0.1.example", "local.example", "xn--bcher-kva.example", "bücher.example", "例え.example.", "МОСКВА.example"}, webForms...) {
		if looksAtHome(h) {
			t.Errorf("%q looks at home", h)
		}
	}
}

// atAddresses has servers at addresses of a test's choosing, each asked about as a real one's is.
func atAddresses(t *testing.T, at map[string]string, pages map[string]func(*http.Request) *http.Response) *web {
	t.Helper()
	w := onWeb(t, pages)
	w.at = at
	return w
}

// follow asks for everything a playlist names, and what those name, and gives back what came.
func follow(get func(method, path string, headers ...string) *httptest.ResponseRecorder, path string) (got []string) {
	w := get("GET", path)
	if w.Code != 200 || !strings.HasPrefix(w.Body.String(), "#EXTM3U") {
		if w.Code != 200 {
			return []string{strconv.Itoa(w.Code)}
		}
		return []string{w.Body.String()}
	}
	for _, at := range regexp.MustCompile(`http://127\.0\.0\.1:\d+/relay/[^"\s]+`).FindAllString(w.Body.String(), -1) {
		got = append(got, follow(get, at)...)
	}
	return got
}

const hls = "application/vnd.apple.mpegurl"

// Links that have to go on working, wherever they're from.
func TestWhatIsFetched(t *testing.T) {
	video, list := answer(200, "film", "Content-Type", "video/mp4"), func(s string) func(*http.Request) *http.Response {
		return answer(200, "#EXTM3U\n"+s, "Content-Type", hls)
	}
	nas := netip.MustParseAddr("192.168.1.5")
	at := func() map[string]string {
		return map[string]string{"media.example": "93.184.216.34", "cdn.example": "2606:4700::1111", "page.example": "1.1.1.1", "nas.example": "192.168.1.5"}
	}
	for _, c := range []struct {
		name  string
		media string
		page  *Page
		pages map[string]func(*http.Request) *http.Response
		want  string
	}{
		{"a public link's public media", "https://media.example/v.mp4", &Page{URL: "https://page.example/w"},
			map[string]func(*http.Request) *http.Response{"https://media.example/v.mp4": answer(302, "", "Location", "https://cdn.example/f"), "https://cdn.example/f": video}, "film"},
		{"playlists in playlists, keys and segments", "https://media.example/v.m3u8", &Page{URL: "https://page.example/w"},
			map[string]func(*http.Request) *http.Response{
				"https://media.example/v.m3u8":     list("#EXT-X-STREAM-INF:BANDWIDTH=1\none/a.m3u8\n"),
				"https://media.example/one/a.m3u8": list("#EXT-X-KEY:METHOD=AES-128,URI=https://cdn.example/key,IV=0x1\n#EXT-X-MAP:URI=\"init\"\n1.ts\nhttps://cdn.example/2.ts\n"),
				"https://cdn.example/key":          answer(200, "key"), "https://media.example/one/init": answer(200, "init"),
				"https://media.example/one/1.ts": answer(200, "1"), "https://cdn.example/2.ts": answer(200, "2")}, "key init 1 2"},
		{"a library at home", "http://nas.example:8096/v.mkv", &Page{URL: "http://nas.example:8096/v.mkv", home: nas},
			map[string]func(*http.Request) *http.Response{"http://nas.example:8096/v.mkv": video}, "film"},
		{"over HTTPS", "https://192.168.1.5:8920/v.mkv", &Page{URL: "https://192.168.1.5:8920/v.mkv", home: nas},
			map[string]func(*http.Request) *http.Response{"https://192.168.1.5:8920/v.mkv": video}, "film"},
		{"sent on from port 80 to 443", "http://nas.example/v.mkv", &Page{URL: "http://nas.example/v.mkv", home: nas},
			map[string]func(*http.Request) *http.Response{"http://nas.example/v.mkv": answer(301, "", "Location", "https://nas.example/v.mkv"), "https://nas.example/v.mkv": video}, "film"},
		{"a home server's link to its own playlists", "http://nas.example:81/l/v.m3u8", &Page{URL: "http://nas.example:81/watch", home: nas},
			map[string]func(*http.Request) *http.Response{
				"http://nas.example:81/l/v.m3u8": list("#EXT-X-STREAM-INF:BANDWIDTH=1\na.m3u8\n"), "http://nas.example:81/l/a.m3u8": list("#EXT-X-KEY:METHOD=AES-128,URI=\"/key\"\n1.ts\n"),
				"http://nas.example:81/key": answer(200, "key"), "http://nas.example:81/l/1.ts": answer(200, "1")}, "key 1"},
		{"a home server's link by name, its media by address", "http://192.168.1.5:81/l/v.m3u8", &Page{URL: "http://nas.example:81/watch", home: nas},
			map[string]func(*http.Request) *http.Response{"http://192.168.1.5:81/l/v.m3u8": list("1.ts\nhttp://nas.example:81/2.ts\nhttp://192.168.1.5:81/3.ts\n"),
				"http://192.168.1.5:81/l/1.ts": answer(200, "1"), "http://nas.example:81/2.ts": answer(200, "2"), "http://192.168.1.5:81/3.ts": answer(200, "3")}, "1 2 3"},
		{"a home server's link by address, its media by name", "http://nas.example:81/v", &Page{URL: "http://192.168.1.5:81/watch", home: nas},
			map[string]func(*http.Request) *http.Response{"http://nas.example:81/v": answer(302, "", "Location", "http://192.168.1.5:81/f"), "http://192.168.1.5:81/f": video}, "film"},
		{"by name on port 80, by address on 443", "https://192.168.1.5/v", &Page{URL: "http://nas.example/watch", home: nas},
			map[string]func(*http.Request) *http.Response{"https://192.168.1.5/v": video}, "film"},
		{"a home server's link to media on the web", "https://media.example/v.mp4", &Page{URL: "http://nas.example:81/watch", home: nas},
			map[string]func(*http.Request) *http.Response{"https://media.example/v.mp4": video}, "film"},
	} {
		t.Run(c.name, func(t *testing.T) {
			at := at()
			atAddresses(t, at, c.pages)
			s, get, log := relayServer(t, c.page, Media{URL: c.media})
			if got := strings.Join(follow(get, s.relays[0].address("v", c.media)), " "); got != c.want || log() != "" {
				t.Errorf("%q, want %q; log: %s", got, c.want, log())
			}
		})
	}
}

// Every way a link's server could send Beam home: nothing is asked there, the reason is kept, and
// the log doesn't say where it led.
func TestWhatIsKeptFromHome(t *testing.T) {
	nas := netip.MustParseAddr("192.168.1.5")
	to := func(url string) func(*http.Request) *http.Response { return answer(302, "", "Location", url) }
	list := func(s string) func(*http.Request) *http.Response {
		return answer(200, "#EXTM3U\n"+s+"\n", "Content-Type", hls)
	}
	type pages = map[string]func(*http.Request) *http.Response
	const media = "https://media.example/v"
	public, home := &Page{URL: "https://media.example/w"}, &Page{URL: "http://nas.example:81/w", home: nas}
	type kept struct {
		name, media string
		page        *Page
		pages       pages
	}
	cases := []kept{
		{"a public page's media at home", "http://nas.example:81/v", public, pages{}},
		{"media at home with no page", "http://nas.example:81/v", nil, pages{}},
		{"a home page's media on another host there", "http://tv.example:81/v", home, pages{}},
		{"a home page's media on another port", "http://nas.example:82/v", home, pages{}},
		{"a home page's media down from its HTTPS", "http://nas.example/v", &Page{URL: "https://nas.example/w", home: nas}, pages{}},
		{"from its own port to another", "http://nas.example:81/v", home, pages{"http://nas.example:81/v": to("http://nas.example:82/x")}},
		{"from its own host to another", "http://nas.example:81/v", home, pages{"http://nas.example:81/v": to("http://tv.example:81/x")}},
		{"home again, by way of the web", "http://nas.example:81/v", home, pages{"http://nas.example:81/v": to("https://media.example/x"), "https://media.example/x": to("http://nas.example:81/y")}},
		{"home again, named by a playlist on the web", "http://nas.example:81/v", home, pages{"http://nas.example:81/v": list("https://media.example/x.m3u8"),
			"https://media.example/x.m3u8": list("http://nas.example:81/y")}},
		{"home again, by way of the web on the same port", "http://nas.example:81/v", home, pages{"http://nas.example:81/v": to("http://media.example:81/x"), "http://media.example:81/x": to("http://192.168.1.5:81/y")}},
		{"home again by name, by way of the web on the same port", "http://nas.example:81/v", home, pages{"http://nas.example:81/v": to("http://media.example:81/x"), "http://media.example:81/x": to("http://nas.example:81/y")}},
		{"a home page's media at another address there", "http://192.168.1.7:81/v", home, pages{}},
		{"a web page's media at home, by an address on its port", "http://192.168.1.5/v", &Page{URL: "http://media.example/w"}, pages{}},
		{"a page that was on the web, and whose name is at home now", "http://nas.example:81/v", &Page{URL: "http://nas.example:81/w"}, pages{}},
		{"a page at home whose name is another address there now", "http://tv.example:81/v", &Page{URL: "http://tv.example:81/w", home: nas}, pages{}},
		{"a redirect, then another", media, public, pages{media: to("https://cdn.example/x"), "https://cdn.example/x": to("http://tv.example/y")}},
		{"a playlist in a playlist", media, public, pages{media: list("a.m3u8"), "https://media.example/a.m3u8": list("http://tv.example/seg.ts")}},
		{"a key without quotes", media, public, pages{media: list("#EXT-X-KEY:METHOD=AES-128,URI=http://tv.example/key,IV=0x1")}},
	}
	for _, ip := range homeForms {
		host := (&url.URL{Host: net.JoinHostPort(ip, "8080")}).Host
		host = strings.Replace(host, "%", "%25", 1)
		cases = append(cases, kept{"a redirect to " + ip, media, public, pages{media: to("http://" + host + "/x")}},
			kept{"a playlist's entry at " + ip, media, public, pages{media: list("http://" + host + "/x.ts")}})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			at := map[string]string{"media.example": "93.184.216.34", "cdn.example": "1.1.1.1", "nas.example": "192.168.1.5", "tv.example": "192.168.1.7"}
			w := atAddresses(t, at, c.pages)
			s, get, log := relayServer(t, c.page, Media{URL: c.media})
			got := follow(get, s.relays[0].address("v", c.media))
			if len(got) != 1 || got[0] != "403" {
				t.Errorf("%q", got)
			}
			if len(w.asked) != len(c.pages) {
				t.Errorf("%d requests for %d pages: %v", len(w.asked), len(c.pages), w.asked)
			}
			why, home := s.Refused(), errLeadsHome("x")
			if strings.Contains(c.name, " 198.1") || strings.Contains(c.name, " fc00::") {
				home = (*Page)(nil).whyKept(&url.URL{Host: "x"}, netip.AddrPortFrom(madeUp[0].Addr(), 80))
			}
			if strings.Contains(c.name, "another port") || strings.Contains(c.name, "own port to another") || strings.Contains(c.name, "down from its HTTPS") {
				own := portOf(must(url.Parse(c.page.URL)))
				home = c.page.whyKept(&url.URL{Host: "nas.example"}, netip.AddrPortFrom(nas, 1))
				if !strings.HasSuffix(home.Message, "port only, here "+own) {
					t.Error(home.Message)
				}
				home.Message = "x," + strings.SplitN(home.Message, " of ", 2)[1]
			}
			_, says, _ := strings.Cut(home.Message, "x,")
			if why == nil || !strings.HasPrefix(why.Message, "the link's video leads to ") || !strings.HasSuffix(why.Message, says) || why.LogMessage != home.LogMessage {
				t.Errorf("the reason: %v", why)
			}
			if log() != "WARN "+home.LogMessage {
				t.Errorf("log: %s", log())
			}
		})
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// Why something wasn't fetched, in words that help: what to do, and never advice already followed.
func TestWhyItIsKept(t *testing.T) {
	nas := netip.MustParseAddr("192.168.1.5")
	home := &Page{URL: "http://nas.example:8096/w", home: nas}
	for _, c := range []struct {
		media, at string
		page      *Page
		says, log string
	}{
		{"http://nas.example:9000/v", "192.168.1.5", home, "leads to port 9000 of 192.168.1.5. For a link to a server at home Rimokon goes to that server and the link's own port only, here 8096", "the link's video leads to another port at home"},
		{"http://192.168.1.5:9000/v", "192.168.1.5", home, "leads to port 9000 of 192.168.1.5. For", "the link's video leads to another port at home"},
		{"http://tv.example:8096/v", "192.168.1.7", home, "leads to 192.168.1.7, on this computer or the home network", "the link's video leads to this computer or the home network"},
		{"https://ads.example/v", "0.0.0.0", nil, "leads nowhere (0.0.0.0): a DNS blocker", "a DNS blocker may be blocking the link's video"},
		{"https://ads.example/v", "::", nil, "leads nowhere (::): a DNS blocker", "a DNS blocker may be blocking the link's video"},
		{"https://0.0.0.0/v", "0.0.0.0", nil, "leads to 0.0.0.0, on this computer", "the link's video leads to this computer or the home network"},
		{"https://cdn.example/v", "198.18.0.7", nil, "leads to 198.18.0.7. VPN and proxy apps", "the link's video leads to an address that a VPN or proxy app made up"},
		{"https://cdn.example/v", "fc00::7", nil, "leads to fc00::7. VPN and proxy apps", "the link's video leads to an address that a VPN or proxy app made up"},
		{"https://cdn.example/v", "fc00:4000::7", nil, "leads to fc00:4000::7, on this", "the link's video leads to this computer or the home network"},
		{"http://nas.example:8096/v", "192.168.1.5", &Page{URL: "http://nas.example:8096/w", missed: true}, "the link's server, 192.168.1.5, didn't answer when Rimokon first tried it", "the link's server didn't answer at first"},
		{"http://tv.example:8096/v", "192.168.1.7", &Page{URL: "http://nas.example:8096/w", missed: true}, "leads to 192.168.1.7, on this computer", "the link's video leads to this computer or the home network"},
		{"http://nas.example:8096/v", "192.168.1.5", &Page{URL: "http://nas.example:8096/w", public: true}, "the link's server, nas.example, is at 192.168.1.5 on the home network, but by a name that anyone could have",
			"the link's server is at home by a name that anyone could have"},
		{"https://nas.example:8096/v", "192.168.1.5", &Page{URL: "https://nas.example:8096/w", public: true},
			"add it as a media library", "the link's server is at home by a name that anyone could have"},
		{"http://:8096/v", "", nil, "at an address with no server's name in it", "the link's video is at an address with no server's name in it"},
		{"http://:8096/v", "", &Page{URL: "http://:8096/w"}, "at an address with no server's name in it", "the link's video is at an address with no server's name in it"},
	} {
		w := atAddresses(t, map[string]string{"nas.example": c.at, "tv.example": c.at, "ads.example": c.at, "cdn.example": c.at}, nil)
		s, get, log := relayServer(t, c.page, Media{URL: c.media})
		if got := follow(get, s.relays[0].address("v", c.media)); !slices.Equal(got, []string{"403"}) || len(w.asked) != 0 {
			t.Errorf("%s: %q", c.media, got)
		}
		if why := s.Refused(); why == nil || !strings.Contains(why.Message, c.says) || log() != "WARN "+c.log {
			t.Errorf("%s: %v; log: %s", c.media, why, log())
		}
	}
}

// Of several addresses, one that an app made up is told of, whichever was tried first.
func TestWhichAddressIsToldOf(t *testing.T) {
	for _, order := range [][]string{{"192.168.1.1:80", "198.18.0.7:80"}, {"198.18.0.7:80", "192.168.1.1:80"}, {"[fd00::1]:80", "[fc00::7]:80", "10.0.0.1:80"}} {
		s := &step{}
		for _, a := range order {
			if guard(context.WithValue(context.Background(), stepKey{}, s), "tcp", a, nil) == nil {
				t.Error("it goes to", a)
			}
		}
		if got := s.kept.Load(); got == nil || !isMadeUp(got.Addr()) {
			t.Errorf("%v: %v", order, got)
		}
	}
}

// A home server's link-local address is its own on its own network only: the same number on
// another of this computer's networks may be another device.
func TestTheHomeServersZone(t *testing.T) {
	s := &step{home: netip.MustParseAddr("fe80::5%eth0")}
	ctx := context.WithValue(context.Background(), stepKey{}, s)
	for a, ok := range map[string]bool{"[fe80::5%eth0]:8096": true, "[fe80::5%eth1]:8096": false, "[fe80::5]:8096": false, "[fe80::6%eth0]:8096": false} {
		if got := guard(ctx, "tcp", a, nil) == nil; got != ok {
			t.Errorf("%s: let through %v", a, got)
		}
	}
	// what visit keeps: the address with its zone
	h := hosting(t, "::1", "0", nil)
	if p := visit(context.Background(), h.url); p.home != netip.MustParseAddr("::1") {
		t.Errorf("visit kept %v", p.home)
	}
}

// Both of a dial's attempts (IPv4 and IPv6 at once) may be refused together: one that an app made
// up is told of, however they meet.
func TestWhichAddressIsToldOfAtOnce(t *testing.T) {
	for range 2000 {
		s := &step{}
		ctx := context.WithValue(context.Background(), stepKey{}, s)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, a := range []string{"192.168.1.1:80", "[fc00::7]:80"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				guard(ctx, "tcp", a, nil)
			}()
		}
		close(start)
		wg.Wait()
		if got := s.kept.Load(); got == nil || !isMadeUp(got.Addr()) {
			t.Fatalf("%v", got)
		}
	}
}

// A request that nobody judged goes nowhere.
func TestNoRequestWithoutAStep(t *testing.T) {
	h := hosting(t, "127.0.0.1", "0", nil)
	if resp, err := relayClient.Get(h.url); err == nil {
		resp.Body.Close()
		t.Error("it was sent")
	}
}

// Never itself: not even for a link to this very address.
func TestTheRelayNeverFetchesFromItself(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "127.0.0.2", "::1", "0.0.0.0", "::ffff:127.0.0.1"} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		u := "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/file/x"
		ip := plain(netip.MustParseAddr(host))
		r := newRelay("k", Media{URL: u}, &Page{URL: u, home: ip}, port)
		asked := make(chan bool, 9)
		go http.Serve(l, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked <- true }))
		why := r.look(context.Background())
		l.Close()
		if why == nil || len(asked) != 0 {
			t.Errorf("%s: %v, asked %d times", host, why, len(asked))
		}
	}
}

// ---------- on real connections ----------

// offTheNetwork runs the tests, and fails them if one had visit connect to the network: to a name
// the test's own DNS server (named) doesn't answer, or an address not on this computer. That's
// refused, and said at the end.
func offTheNetwork(run func() int) int {
	var mu sync.Mutex
	var reached []string
	real := visitDial
	visitDial = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(address)
		if ip, err := netip.ParseAddr(host); !(err == nil && ip.IsLoopback()) && dns.Load() == nil {
			mu.Lock()
			reached = append(reached, address)
			mu.Unlock()
			return nil, errors.New("a test's visit to " + address + " was kept off the network")
		}
		return real(ctx, network, address)
	}
	defer func() { visitDial = real }()
	code := run()
	if len(reached) > 0 {
		fmt.Println("FAIL: tests had visit connect to the network:", strings.Join(reached, ", "))
		code = 1
	}
	return code
}

// names is a DNS server's answers, which a test can change. Go's own resolver is replaced once,
// before any test: a look-up given up on may still be reading it when the next one starts.
type names struct {
	mu   sync.Mutex
	has  map[string][]string
	addr string
}

var dns atomic.Pointer[names]

func init() {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		if d := dns.Load(); d != nil {
			return (&net.Dialer{}).DialContext(ctx, "udp4", d.addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}}
}

func (d *names) set(name string, ips ...string) { d.mu.Lock(); d.has[name] = ips; d.mu.Unlock() }

func named(t *testing.T) *names {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	d := &names{has: map[string][]string{}, addr: pc.LocalAddr().String()}
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			q, i := buf[:n], 12
			var labels []string
			for q[i] != 0 {
				labels = append(labels, string(q[i+1:i+1+int(q[i])]))
				i += 1 + int(q[i])
			}
			d.mu.Lock()
			ips, known := d.has[strings.Join(labels, ".")]
			d.mu.Unlock()
			r := append([]byte{q[0], q[1], 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0}, q[12:i+5]...)
			if !known {
				r[3] |= 3 // no such name
			}
			for _, s := range ips {
				ip := netip.MustParseAddr(s)
				if kind := map[bool]byte{true: 1, false: 28}[ip.Is4()]; kind == q[i+2] {
					b := ip.AsSlice()
					r[7]++
					r = append(append(r, 0xc0, 12, 0, kind, 0, 1, 0, 0, 0, 0, 0, byte(len(b))), b...)
				}
			}
			pc.WriteTo(r, from)
		}
	}()
	dns.Store(d)
	t.Cleanup(func() { dns.Store(nil); pc.Close() })
	return d
}

// onTheWeb is an address of this computer's that counts as one on the web until the test is over.
func onTheWeb(t *testing.T) string {
	t.Helper()
	for _, a := range []string{"::1", "127.0.0.2"} {
		l, err := net.Listen("tcp", net.JoinHostPort(a, "0"))
		if err != nil {
			continue
		}
		l.Close()
		ip := netip.MustParseAddr(a)
		atHome = func(a netip.Addr) bool { return plain(a) != ip && homeAddress(a) }
		t.Cleanup(func() { atHome = homeAddress })
		return a
	}
	t.Fatal("no second loopback address")
	return ""
}

// host is a server at an address, at any free port or a given one, and what it was asked.
type host struct {
	url, port string
	mu        sync.Mutex
	asked     []string
	conns     atomic.Int32
}

func (h *host) was() []string { h.mu.Lock(); defer h.mu.Unlock(); return slices.Clone(h.asked) }

func hosting(t *testing.T, ip, port string, pages map[string]string) *host {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort(ip, port))
	if err != nil {
		t.Fatal(err)
	}
	return hostingOn(t, l, pages)
}

func hostingOn(t *testing.T, l net.Listener, pages map[string]string) *host {
	t.Helper()
	h := &host{url: "http://" + l.Addr().String()}
	_, h.port, _ = net.SplitHostPort(l.Addr().String())
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.asked = append(h.asked, r.Method+" "+r.RequestURI)
		page, ok := pages[r.URL.Path]
		h.mu.Unlock()
		if to, moved := strings.CutPrefix(page, "-> "); moved {
			w.Header().Set("Location", to)
			w.WriteHeader(302)
			return
		}
		if !ok {
			w.WriteHeader(404)
			return
		}
		kind := map[string]string{".m3u8": hls, ".ts": "video/mp2t", ".mp4": "video/mp4", ".mpd": "application/dash+xml"}[mediaExt(r.URL.String())]
		w.Header()["Content-Type"] = []string{kind}
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(page))
	}), ConnState: func(_ net.Conn, now http.ConnState) {
		if now == http.StateNew {
			h.conns.Add(1)
		}
	}}
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
	return h
}

func TestWhereALinkIs(t *testing.T) {
	web, d := onTheWeb(t), named(t)
	home := hosting(t, "127.0.0.1", "0", nil)
	out := hosting(t, web, "0", nil)
	d.set("nas.test", "127.0.0.1", "10.255.0.9")
	d.set("nas.lan", "127.0.0.1", "10.255.0.9")
	d.set("nas.home.arpa", "127.0.0.1")
	d.set("page.test", web)
	for link, want := range map[string]string{
		home.url + "/w":                         "127.0.0.1",
		"http://127.1:" + home.port:             "127.0.0.1",
		"http://me:secret@nas.lan:" + home.port: "127.0.0.1", // and not all that the name says
		"http://nas.home.arpa:" + home.port:     "127.0.0.1",
		// A name that anyone could have isn't at home, wherever its DNS says it is: its owner says
		"http://nas.test:" + home.port:        "",
		out.url + "/w":                        "",
		"http://page.test:" + out.port + "/w": "",
		"http://gone.test/":                   "",
		"http://127.0.0.1:1/":                 "", // nothing there
	} {
		p := visit(context.Background(), link)
		got := ""
		if p.home.IsValid() {
			got = p.home.String()
		}
		missed := strings.Contains(link, "gone.test") || strings.HasSuffix(link, ":1/")
		if got != want || p.URL != link || p.missed != missed || p.public != strings.Contains(link, "nas.test") {
			t.Errorf("%s: at home at %s, want %s; missed %v; public %v", link, got, want, p.missed, p.public)
		}
	}
	if len(home.was())+len(out.was()) != 0 {
		t.Error("a visit asks for something")
	}
}

// A name is looked up again for each connection, and may have another answer by then.
func TestANameThatChanges(t *testing.T) {
	web, d := onTheWeb(t), named(t)
	pages := map[string]string{"/v.m3u8": "#EXTM3U\n1.ts\n", "/1.ts": "seg", "/v": "film"}
	var home *host
	out := hostingOn(t, simtest.SamePort(t, web, func() string { home = hosting(t, "127.0.0.1", "0", pages); return home.port }), pages)
	link := "http://page.test:" + home.port
	ask := func(page *Page) (*Server, func() []string) {
		s, get, _ := relayServer(t, page, Media{URL: link + "/v.m3u8"})
		return s, func() []string { return follow(get, s.relays[0].address("v", "v.m3u8")) }
	}

	d.set("page.test", web)
	page := visit(context.Background(), link)
	s, play := ask(page)
	if got := play(); !slices.Equal(got, []string{"seg"}) {
		t.Fatal(got)
	}
	before := len(out.was())
	d.set("page.test", "127.0.0.1") // between yt-dlp's look-up, or an earlier one, and this connection
	if got := play(); !slices.Equal(got, []string{"403"}) || s.Refused() == nil || len(home.was()) != 0 || len(out.was()) != before {
		t.Errorf("%q, %v, %q", got, s.Refused(), home.was())
	}
	// Both answers at once: the one on the web is taken, whichever comes first
	for _, both := range [][]string{{"127.0.0.1", web}, {web, "127.0.0.1"}} {
		d.set("page.test", both...)
		if got := play(); !slices.Equal(got, []string{"seg"}) || len(home.was()) != 0 {
			t.Errorf("%v: %q, %q", both, got, home.was())
		}
	}

	// And a library's name that's at home plays, until it's somewhere else there: the user gave it
	d.set("page.test", "127.0.0.1")
	_, play = ask(visit(context.Background(), link))
	if got := play(); !slices.Equal(got, []string{"403"}) || len(home.was()) != 0 {
		t.Errorf("a link's: %q, %q", got, home.was())
	}
	_, play = ask(visit(theUsersOwn(context.Background()), link))
	if got := play(); !slices.Equal(got, []string{"seg"}) || len(home.was()) != 2 {
		t.Errorf("at home: %q, %q", got, home.was())
	}
	d.set("page.test", "0.0.0.0") // this computer too
	if got := play(); !slices.Equal(got, []string{"403"}) || len(home.was()) != 2 {
		t.Errorf("elsewhere at home: %q, %q", got, home.was())
	}
}

// Jellyfin at home over HTTPS, on a real connection.
func TestAHomeServerOverHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "film") }))
	defer srv.Close()
	was := relayClient
	defer func() { relayClient = was }()
	tr := was.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: x509.NewCertPool()}
	tr.TLSClientConfig.RootCAs.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	relayClient = &http.Client{Transport: tr, CheckRedirect: was.CheckRedirect}
	for _, visited := range []bool{true, false} {
		page := &Page{URL: srv.URL}
		if visited {
			page = visit(context.Background(), srv.URL)
		}
		s, get, _ := relayServer(t, page, Media{URL: srv.URL + "/v"})
		if got := follow(get, s.relays[0].address("v", "v")); got[0] != map[bool]string{true: "film", false: "403"}[visited] {
			t.Errorf("visited %v: %q", visited, got)
		}
	}
}

// Through the user's proxy, a name whose DNS leads home isn't fetched from: the proxy would go
// there. With CAST_PROXY_DNS=1, where the user says the proxy looks names up itself, one the DNS
// doesn't answer is the proxy's to find, and an address that a VPN or proxy app made up for
// every name is its own, as that app is the proxy: the proxy is given those names. A name the
// DNS answers is given as its address, a CONNECT, as without the setting (guard_rebind_test.go).
func TestANameThatLeadsHomeThroughAProxy(t *testing.T) {
	t.Setenv("CAST_PROXY_DNS", "1")
	d := named(t)
	var mu sync.Mutex
	var asked []string
	var proxy *httptest.Server
	proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect { // to this server itself
			mu.Lock()
			asked = append(asked, "CONNECT "+r.Host)
			mu.Unlock()
			out, err := net.Dial("tcp", proxy.Listener.Addr().String())
			if err != nil {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			defer out.Close()
			w.WriteHeader(http.StatusOK)
			in, rw, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			defer in.Close()
			go io.Copy(out, rw)
			io.Copy(in, out)
			return
		}
		if r.URL.Host != "" { // not through a CONNECT
			mu.Lock()
			asked = append(asked, r.URL.Host)
			mu.Unlock()
		}
		if r.URL.Path == "/v.m3u8" {
			w.Header().Set("Content-Type", hls)
			io.WriteString(w, "#EXTM3U\nhttp://sneaky.example/1.ts\nhttp://cdn.example/2.ts\nhttp://faked.example/3.ts\nhttp://unknown.example/4.ts\nhttp://both.example/5.ts\nhttp://blocked.example/6.ts\n")
			return
		}
		io.WriteString(w, "by proxy")
	}))
	defer proxy.Close()
	was := proxyOf
	proxyOf = func(*http.Request) (*url.URL, error) { return url.Parse(proxy.URL) }
	defer func() { proxyOf = was }()
	d.set("sneaky.example", "192.168.1.7")
	d.set("cdn.example", "93.184.216.34")
	d.set("faked.example", "198.18.0.5")
	d.set("both.example", "93.184.216.34", "10.0.0.8") // the proxy may take either
	d.set("blocked.example", "0.0.0.0")
	s, get, _ := relayServer(t, &Page{URL: "http://media.example/w"}, Media{URL: "http://media.example/v.m3u8"})
	got := follow(get, s.relays[0].address("v", "v.m3u8"))
	if want := []string{"403", "by proxy", "by proxy", "by proxy", "403", "403"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"media.example", "CONNECT 93.184.216.34:80", "faked.example", "unknown.example"}; !slices.Equal(asked, want) {
		t.Errorf("the proxy was asked for %q, want %q", asked, want)
	}
	if why := s.Refused(); why == nil || !strings.Contains(why.Message, "192.168.1.7") {
		t.Errorf("%v", why)
	}
}

// Through a proxy, the link's own host is judged too: by a name that anyone could have, it may
// lead home only because its owner says so (as for a link without a proxy, visit). By a name that
// only a home network has, or the user's own (a library's), it plays; and over HTTPS, where the
// name's certificate says who's there.
func TestALinksOwnNameThroughAProxy(t *testing.T) {
	d := named(t)
	var mu sync.Mutex
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.Host)
		mu.Unlock()
		if r.Method == http.MethodConnect {
			w.WriteHeader(502) // no tunnel: what matters is that it was asked
			return
		}
		switch r.URL.Path {
		case "/v.m3u8":
			w.Header().Set("Content-Type", hls)
			io.WriteString(w, "#EXTM3U\n1.ts\n")
		case "/redir":
			http.Redirect(w, r, "http://"+r.Host+"/v.mp4", 302)
		case "/hop.m3u8": // by way of another server, and back
			w.Header().Set("Content-Type", hls)
			io.WriteString(w, "#EXTM3U\nhttp://elsewhere.example/away.m3u8\n")
		case "/away.m3u8":
			w.Header().Set("Content-Type", hls)
			io.WriteString(w, "#EXTM3U\nhttp://xn--bcher-kva.example/1.ts\n")
		default:
			io.WriteString(w, "by proxy")
		}
	}))
	defer proxy.Close()
	was := proxyOf
	proxyOf = func(*http.Request) (*url.URL, error) { return url.Parse(proxy.URL) }
	defer func() { proxyOf = was }()
	for _, name := range []string{"sneaky.example", "nas.lan", "lib.example", "films.example", "xn--bcher-kva.example"} {
		d.set(name, "192.168.1.7")
	}
	for _, c := range []struct {
		page, media string
		own         bool
		want        []string
		proxied     bool
	}{
		{"http://sneaky.example/w", "http://sneaky.example/v.mp4", false, []string{"403"}, false},
		{"http://SNEAKY.example./w", "http://SNEAKY.example./v.mp4", false, []string{"403"}, false},
		{"http://sneaky.example/w", "http://sneaky.example/v.m3u8", false, []string{"403"}, false},
		{"http://sneaky.example/w", "http://sneaky.example/redir", false, []string{"403"}, false},
		{"http://nas.lan/w", "http://nas.lan/v.m3u8", false, []string{"by proxy"}, true},
		{"http://lib.example/w", "http://lib.example/v.mp4", true, []string{"by proxy"}, true},
		// The proxy is asked for its ASCII name, which the playlist's own entries then have: they're
		// the page's all the same
		{"http://bücher.example/w", "http://bücher.example/v.m3u8", true, []string{"by proxy"}, true},
		{"http://bücher.example/w", "http://bücher.example/v.m3u8", false, []string{"403"}, false},
		// The page's name in another server's playlist is that server's word only
		{"http://bücher.example/w", "http://bücher.example/hop.m3u8", true, []string{"403"}, true},
		{"https://films.example/w", "https://films.example/v.mp4", false, []string{"502"}, true},
	} {
		mu.Lock()
		asked = nil
		mu.Unlock()
		ctx := context.Background()
		if c.own {
			ctx = theUsersOwn(ctx)
		}
		s, get, _ := relayServer(t, visit(ctx, c.page), Media{URL: c.media})
		got := follow(get, s.relays[0].address("v", mediaExt(c.media)))
		mu.Lock()
		proxied := len(asked) > 0
		mu.Unlock()
		if len(got) > 0 && c.want[0] == "502" && got[0] != "403" {
			got = []string{"502"} // whatever the failed tunnel made of it
		}
		if !slices.Equal(got, c.want) || proxied != c.proxied {
			t.Errorf("%s: %q, proxied %v (%q)", c.media, got, proxied, asked)
		}
	}
}

// What the DNS says when a name a proxy is asked for is looked up: a name it has no such name for
// is the proxy's to find; one it fails to answer isn't fetched, as it may lead home.
func TestANameTheDNSFailsThroughAProxy(t *testing.T) {
	was, wasLookup := proxyOf, lookupIP
	proxyOf = func(*http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:9") }
	defer func() { proxyOf, lookupIP = was, wasLookup }()
	for _, c := range []struct {
		err  error
		home bool
		bad  bool
	}{
		{&net.DNSError{Err: "no such host", Name: "x.example", IsNotFound: true}, false, false},
		{&net.DNSError{Err: "server misbehaving", Name: "x.example", IsTemporary: true}, false, true},
		{&net.DNSError{Err: "i/o timeout", Name: "x.example", IsTimeout: true}, false, true},
		{context.Canceled, false, true},
	} {
		lookupIP = func(context.Context, string) ([]netip.Addr, error) { return nil, c.err }
		ans, err := leadsHome(context.Background(), "x.example", 80)
		home := ans.home.IsValid()
		if home != c.home || (err != nil) != c.bad {
			t.Errorf("%v: home %v, err %v", c.err, home, err)
		}
		if c.bad && !errors.Is(c.err, context.Canceled) {
			const address = "http://x.example/v?token=an-example-token"
			s, _, log := relayServer(t, &Page{URL: "http://page.example/"}, Media{URL: address})
			why := s.relays[0].look(t.Context())
			if why == nil || !strings.Contains(why.Message, "DNS lookup for x.example failed") ||
				!strings.Contains(why.Message, "NO_PROXY") || strings.Contains(why.Message, "an-example-token") {
				t.Errorf("%v: refusal = %v", c.err, why)
			}
			if got := log(); got != "WARN a DNS lookup failed while checking a proxied cast" {
				t.Errorf("%v: log = %q", c.err, got)
			}
		}
	}
	// It doesn't wait on the DNS for long
	lookupIP = func(ctx context.Context, _ string) ([]netip.Addr, error) { <-ctx.Done(); return nil, ctx.Err() }
	start := time.Now()
	if _, err := leadsHome(context.Background(), "x.example", 80); err == nil || time.Since(start) > lookupWait+2*time.Second {
		t.Error(err, time.Since(start))
	}
}

// A cast stopped while the name a proxy is asked for is being looked up is stopped: the lookup's
// failure is the stop's, not the DNS's, so nothing is refused, said or logged (#367).
func TestACastStoppedDuringAProxiedNamesLookup(t *testing.T) {
	was, wasLookup := proxyOf, lookupIP
	proxyOf = func(*http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:9") }
	defer func() { proxyOf, lookupIP = was, wasLookup }()
	asked := make(chan struct{})
	lookupIP = func(ctx context.Context, _ string) ([]netip.Addr, error) {
		close(asked)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s, _, log := relayServer(t, &Page{URL: "http://page.example/"}, Media{URL: "http://x.example/v"})
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		<-asked
		stop()
	}()
	why := s.relays[0].look(ctx)
	select {
	case <-asked:
	default:
		stop()
		t.Fatal("the name was never looked up")
	}
	if why != nil {
		t.Errorf("refused %v", why)
	}
	if got := log(); got != "" {
		t.Errorf("log = %q", got)
	}
}

// An HTTPS link by a public name at home (split DNS: films.mydomain.com, with its certificate,
// behind Caddy) is at home when the address visit connected to shows a certificate for that
// name: whoever points a name at a home address can't have a device there show one.
func TestAPublicNameAtHomeOverHTTPS(t *testing.T) {
	d := named(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "film") }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	trusted := x509.NewCertPool()
	trusted.AddCert(srv.Certificate()) // it's for example.com (and 127.0.0.1)
	wasRoots, wasClient := visitRoots, relayClient
	defer func() { visitRoots, relayClient = wasRoots, wasClient }()
	tr := wasClient.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: trusted}
	relayClient = &http.Client{Transport: tr, CheckRedirect: wasClient.CheckRedirect}
	d.set("example.com", "127.0.0.1")
	d.set("films.example", "127.0.0.1")
	for _, c := range []struct {
		link  string
		roots *x509.CertPool
		home  bool
		says  string
	}{
		{"https://example.com:" + port + "/w", trusted, true, ""},
		{"https://films.example:" + port + "/w", trusted, false, "couldn't verify its certificate for that name"},          // another name's
		{"https://example.com:" + port + "/w", x509.NewCertPool(), false, "couldn't verify its certificate for that name"}, // nobody's
		{"http://example.com:" + port + "/w", trusted, false, "or its https:// link"},
	} {
		visitRoots = c.roots
		page := visit(context.Background(), c.link)
		if page.home.IsValid() != c.home {
			t.Errorf("%s: at home %v", c.link, page.home)
			continue
		}
		u, _ := url.Parse(c.link)
		s, get, _ := relayServer(t, page, Media{URL: u.Scheme + "://" + u.Host + "/v"})
		got := follow(get, s.relays[0].address("v", "v"))
		if c.home {
			if !slices.Equal(got, []string{"film"}) {
				t.Errorf("%s: %q, %v", c.link, got, s.Refused())
			}
			continue
		}
		if why := s.Refused(); !slices.Equal(got, []string{"403"}) || why == nil || !strings.Contains(why.Message, c.says) {
			t.Errorf("%s: %q, %v", c.link, got, why)
		}
	}
}

// The certificate is asked of the address visit connected to, not of the name again: a name that
// answers a second look-up with another address (a server on the web with a certificate for it)
// doesn't vouch for the device at home.
func TestACertificateFromTheVisitedAddress(t *testing.T) {
	web, d := onTheWeb(t), named(t)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "film") }))
	srv.Listener.Close()
	var port string
	home := hostingOn(t, simtest.SamePort(t, "127.0.0.1", func() string { // a device at home, with no certificate for the name
		l, err := net.Listen("tcp", net.JoinHostPort(web, "0"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		srv.Listener = l
		_, port, _ = net.SplitHostPort(l.Addr().String())
		return port
	}), nil)
	srv.StartTLS()
	defer srv.Close()
	trusted := x509.NewCertPool()
	trusted.AddCert(srv.Certificate())
	wasRoots, wasDial := visitRoots, visitDial
	defer func() { visitRoots, visitDial = wasRoots, wasDial }()
	visitRoots = trusted
	d.set("example.com", "127.0.0.1")
	visitDial = func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := wasDial(ctx, network, address)
		d.set("example.com", web) // from now on, the name is on the web
		return c, err
	}
	page := visit(context.Background(), "https://example.com:"+port+"/w")
	if page.home.IsValid() || !page.public {
		t.Errorf("at home at %v, public %v", page.home, page.public)
	}
	if home.conns.Load() != 1 {
		t.Errorf("%d connections to the device at home", home.conns.Load())
	}
}

// The user's own proxy, from the environment, which Go reads once: so in a process of its own.
func TestAProxyFromTheEnvironment(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_PROXIED") != "" {
		proxied(t)
		return
	}
	var mu sync.Mutex
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.RequestURI)
		mu.Unlock()
		switch r.URL.Path {
		case "/v.m3u8":
			w.Header().Set("Content-Type", hls)
			io.WriteString(w, "#EXTM3U\nhttp://cdn.example/1.ts\nhttp://192.168.1.1/2.ts\nhttp://nas.local/3.ts\nhttp://[::ffff:10.0.0.1]/4.ts\nhttp://0x7f.1./5.ts\nhttp://bücher.example:81/6.ts\nhttp://１２７.0.0.1/7.ts\nhttp://ｍedia.example/8.ts\n")
		default:
			io.WriteString(w, "by proxy")
		}
	}))
	defer proxy.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAProxyFromTheEnvironment$", "-test.v")
	// (CAST_PROXY_DNS=1: the proxy finds the names, which this computer's DNS doesn't know)
	cmd.Env = append(os.Environ(), "RIMOKON_TEST_PROXIED=1", "http_proxy="+proxy.URL, "HTTP_PROXY="+proxy.URL, "no_proxy=", "NO_PROXY=", "CAST_PROXY_DNS=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := []string{"http://media.example/v.m3u8", "http://cdn.example/1.ts", "http://xn--bcher-kva.example:81/6.ts", "http://media.example/8.ts", "http://192.168.1.5:8096/v"}
	if !slices.Equal(asked, want) {
		t.Errorf("the proxy was asked for %q, want %q", asked, want)
	}
}

// The developer's own proxy has no part in the tests: names that only they answer go nowhere
// through it. In a process of its own, as Go reads the environment once.
func TestNotTheDevelopersProxy(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_PROXIED") != "" {
		t.Skip("in TestAProxyFromTheEnvironment's process")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^(TestWhereALinkIs|TestANameThatChanges|TestWhyItIsKept)$", "-test.count=1")
	nowhere := "http://127.0.0.1:9"
	cmd.Env = append(os.Environ(), "http_proxy="+nowhere, "HTTP_PROXY="+nowhere, "https_proxy="+nowhere, "HTTPS_PROXY="+nowhere, "no_proxy=", "NO_PROXY=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func proxied(t *testing.T) {
	named(t) // a DNS that knows none of the names: the proxy finds them
	page := visit(context.Background(), "http://media.example/w")
	s, get, _ := relayServer(t, page, Media{URL: "http://media.example/v.m3u8"})
	if got := follow(get, s.relays[0].address("v", "v.m3u8")); !slices.Equal(got, []string{"by proxy", "403", "403", "403", "403", "by proxy", "403", "by proxy"}) || s.Refused() == nil {
		t.Errorf("%q, %v", got, s.Refused())
	}
	// Nothing goes around the proxy, not even to see where a link is (Go asks no proxy for 127.0.0.1)
	here := hosting(t, "127.0.0.1", "0", nil)
	if p := visit(context.Background(), "http://0.0.0.0:"+here.port+"/v"); p.home.IsValid() {
		t.Errorf("visited without the proxy: %v", p.home)
	}
	// A server at home that the proxy is asked for, as the link says
	link := "http://192.168.1.5:8096/v"
	s, get, _ = relayServer(t, visit(context.Background(), link), Media{URL: link})
	if got := follow(get, s.relays[0].address("v", "v")); !slices.Equal(got, []string{"by proxy"}) {
		t.Errorf("at home: %q, %v", got, s.Refused())
	}
	for _, v := range s.ffmpegEnv(&Conversion{Inputs: []string{"http://127.0.0.1:1/relay/x/v"}}) {
		if name, value, _ := strings.Cut(v, "="); strings.HasSuffix(strings.ToLower(name), "_proxy") && v != "no_proxy=" && value != "http://127.0.0.1:"+strconv.Itoa(s.port()) {
			t.Errorf("ffmpeg gets %s", v)
		}
	}
}

// ---------- playlists ----------

func TestAPlaylistsTags(t *testing.T) {
	const to = "http://127.0.0.1:5/relay/KEY/"
	for tag, want := range map[string]string{
		`#EXT-X-KEY:METHOD=AES-128,URI=https://a.example/key,IV=0x1`: `#EXT-X-KEY:METHOD=AES-128,URI="` + to + `0",IV=0x1`,
		`#EXT-X-MAP:URI=https://a.example/i.mp4`:                     `#EXT-X-MAP:URI="` + to + `0.mp4"`,
		`#EXT-X-MAP:URI=init.mp4 ,BYTERANGE="1@0"`:                   `#EXT-X-MAP:URI="` + to + `0.mp4" ,BYTERANGE="1@0"`,
		`#EXT-X-MAP:URI="https://a.example/i.mp4`:                    `#EXT-X-MAP:URI="` + to + `0.mp4"`,
		`#EXT-X-MAP:URI="\https://a.example/i.mp4"`:                  `#EXT-X-MAP:URI="` + to + `0.mp4"`,
		`#EXT-X-MAP:X=a"b,URI=https://a.example/i.mp4`:               `#EXT-X-MAP:X=a"b,URI="` + to + `0.mp4"`,
		`#EXT-X-MEDIA:NAME="a URI=b",GROUP-ID="x, y",URI="s.m3u8"`:   `#EXT-X-MEDIA:NAME="a URI=b",GROUP-ID="x, y",URI="` + to + `0.m3u8"`,
		`#EXT-X-MEDIA:NAME="no more"  , DEFAULT=YES, URI`:            `#EXT-X-MEDIA:NAME="no more"  , DEFAULT=YES, URI`,
		`#EXT-X-KEY:METHOD=SAMPLE-AES,URI="skd://k",KEYFORMAT="x"`:   `#EXT-X-KEY:METHOD=SAMPLE-AES,URI="skd://k",KEYFORMAT="x"`,
		`#EXT-X-KEY:URI="data:text/plain;base64,AA==",X=1`:           `#EXT-X-KEY:URI="data:text/plain;base64,AA==",X=1`,
		`#EXT-X-KEY:URI="urn:uuid:1"`:                                `#EXT-X-KEY:URI="urn:uuid:1"`,
		`#EXT-X-DATERANGE:X-ASSET-URI="https://a.example/x"`:         `#EXT-X-DATERANGE:X-ASSET-URI="https://a.example/x"`,
		`# see URI=https`:   `# see URI=https`,
		`#EXTINF:2,a title`: `#EXTINF:2,a title`,
	} {
		r := newRelay("KEY", Media{URL: "https://m.example/v.m3u8"}, nil, 5)
		if got, err := r.rewrite(tag, "https://m.example/v.m3u8", false); err != nil || got != want+"\n" {
			t.Errorf("%s\n got %s (%v)\nwant %s", tag, got, err, want)
		}
	}
}

// A playlist is one by what's in it: it may come from an address, and with a type, that say nothing.
func TestAPlaylistByItsStart(t *testing.T) {
	const list = "#EXTM3U\n#EXTINF:2,\nhttps://cdn.example/1.ts\n"
	part := func(r *http.Request) *http.Response {
		if r.Header.Get("Range") == "" {
			return answer(200, list)(r)
		}
		return answer(206, list[:20], "Content-Range", "bytes 0-19/50")(r)
	}
	for _, c := range []struct {
		media, body, want string
		page              func(*http.Request) *http.Response
		ranges            string
	}{
		{"https://m.example/live.m3u8", list, "seg", answer(200, list, "Content-Type", "application/octet-stream"), ""},
		{"https://m.example/live", list, "seg", answer(200, "\xef\xbb\xbf"+list), "bytes=0-"},
		{"https://m.example/live", list, "seg", part, "bytes=0-"},
		{"https://m.example/live", list, list, answer(206, list), "bytes=700-"}, // from further in: anything may look so
		{"https://m.example/live", list, "#EXTM3X\n", answer(200, "#EXTM3X\n"), "bytes=0-"},
	} {
		onWeb(t, map[string]func(*http.Request) *http.Response{c.media: answer(302, "", "Location", "https://edge.example/get?id=1"), "https://edge.example/get?id=1": c.page,
			"https://cdn.example/1.ts": answer(200, "seg")})
		s, get, _ := relayServer(t, nil, Media{URL: c.media})
		asks := func(method, path string, _ ...string) *httptest.ResponseRecorder {
			return get(method, path, "Range", c.ranges)
		}
		w := asks("GET", s.relays[0].address("v", c.media))
		got := w.Body.String()
		if at := regexp.MustCompile(`http://127\S+`).FindString(got); at != "" {
			got = get("GET", at).Body.String()
		}
		if got != c.want {
			t.Errorf("%s, %s: %d %q", c.media, c.ranges, w.Code, got)
		}
	}
}

// Entries that only look like web addresses, or are ffmpeg's own kinds: the playlist is refused,
// and the reason kept.
func TestAPlaylistWithOtherAddresses(t *testing.T) {
	for _, entry := range []string{"https:127.0.0.1/x.ts", "http:127.0.0.1:80/x.ts", "HTTPS:nas/x.ts", "http:/127.0.0.1/x.ts", "https:", "httpproxy:127.0.0.1:80",
		"httpproxy://127.0.0.1/x.ts", "tcp://127.0.0.1:80", "crypto:http://127.0.0.1/x", "crypto+http://127.0.0.1/x", "hls+http://127.0.0.1/x", "file:///etc/passwd",
		"concat:http://127.0.0.1/a|b", "subfile,,start,0,end,9,,:/etc/passwd", "udp://224.0.0.1:1", "cache:http://127.0.0.1/"} {
		for _, base := range []string{"https://m.example/v.m3u8", "http://m.example/v.m3u8"} {
			for _, line := range []string{entry, "#EXT-X-KEY:METHOD=AES-128,URI=" + strings.SplitN(entry, ",", 2)[0], `#EXT-X-MAP:URI="` + entry + `"`} {
				r := newRelay("KEY", Media{URL: base}, nil, 5)
				_, err := r.rewrite("#EXTM3U\nok.ts\n"+line, base, false)
				if strings.HasSuffix(line, "URI=subfile") { // all that ffmpeg reads of it: a name
					continue
				}
				if err != errPlaylist || r.refused() != errPlaylist || r.order.Len() != 0 {
					t.Errorf("%s in %s: %v", line, base, err)
				}
			}
		}
	}
	r := newRelay("KEY", Media{URL: "https://m.example/v.m3u8"}, nil, 5)
	if got, err := r.rewrite("#EXTM3U\n#\x00http://127.0.0.1/x.ts", "https://m.example/v.m3u8", false); err == nil {
		t.Errorf("a line that ends early for ffmpeg: %q", got)
	}
	// Names that start like them
	if _, err := r.rewrite("#EXTM3U\nfile.ts\ntcp/1.ts\nhttp.ts\ndata:,x\ncrypto.ts?a=b:c,d\n", "https://m.example/v.m3u8", false); err != nil || r.order.Len() != 4 {
		t.Errorf("%v, %d kept", err, r.order.Len())
	}
}

// ---------- DASH ----------

func packed(s string) string {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	io.WriteString(w, s)
	w.Close()
	return b.String()
}

const mpd = `<MPD xmlns="urn:mpeg:dash:schema:mpd:2011"></MPD>`

func id3(size int, flags byte) string {
	tag := "ID3\x04\x00" + string(flags) + string([]byte{0, byte(size >> 14), byte(size >> 7 & 0x7f), byte(size & 0x7f)}) + strings.Repeat("x", size)
	if flags != 0 {
		tag += "3DI\x04\x00\x10\x00\x00\x00\x00"
	}
	return tag
}

func TestADASHManifestInAnyDress(t *testing.T) {
	for name, body := range map[string]string{
		"as it is": mpd, "after the XML's own line": `<?xml version="1.0"?>` + "\n" + mpd, "after a byte order mark": "\xef\xbb\xbf" + mpd,
		"after white space": " \r\n\t\v\f" + mpd, "after a comment": "<!-- < <MP <M a film -->" + mpd, "after a long one": "<!--" + strings.Repeat("x", 60<<10) + "-->" + mpd,
		"in small letters": strings.ToLower(mpd), "packed": packed("\xef\xbb\xbf <!-- x -->" + mpd), "after white space, packed": "\n" + packed(mpd),
		"after ID3 tags": id3(300, 0) + id3(5, 0x10) + " " + mpd, "twice <": "<" + mpd,
	} {
		onWeb(t, map[string]func(*http.Request) *http.Response{"https://m.example/v.mp4": answer(200, body, "Content-Type", "video/mp4")})
		path, get, log := relaying(t, Media{URL: "https://m.example/v.mp4"}, "")
		if got := get("GET", path); got.Code != 403 || strings.Contains(strings.ToLower(got.Body.String()), "mpd") || log() != "WARN the link's video is a DASH manifest" {
			t.Errorf("%s: %d, %s", name, got.Code, log())
		}
	}
	for name, page := range map[string]func(*http.Request) *http.Response{
		"called a playlist": answer(200, mpd, "Content-Type", hls), "by its type alone": answer(200, "<!--"+strings.Repeat("x", 99<<10)+"-->"+mpd, "Content-Type", "Application/DASH+xml"),
	} {
		onWeb(t, map[string]func(*http.Request) *http.Response{"https://m.example/v.mp4": page})
		path, get, _ := relaying(t, Media{URL: "https://m.example/v.mp4"}, "")
		if got := get("GET", path); got.Code != 403 {
			t.Errorf("%s: %d", name, got.Code)
		}
	}
	for name, body := range map[string]string{
		"nothing": "", "a page": "<!doctype html><html>MPD <mp", "a video": "\x00\x00\x00\x18ftypmp42<MPD", "sound": id3(300, 0) + "\xff\xfb<MPD", "a tag cut short": "ID3\x04",
		"not packed after all": "\x1f\x8b nonsense", "a packed page": packed("<html>"), "white space": strings.Repeat(" ", 70<<10), "I": "I",
	} {
		onWeb(t, map[string]func(*http.Request) *http.Response{"https://m.example/v.mp4": answer(200, body)})
		path, get, log := relaying(t, Media{URL: "https://m.example/v.mp4"}, "")
		if got := get("GET", path); got.Code != 200 || got.Body.String() != body || log() != "" {
			t.Errorf("%s: %d, %d bytes of %d, %s", name, got.Code, got.Body.Len(), len(body), log())
		}
	}
}

// A live video's first bytes go on as they come: they aren't held until there's more to look at.
func TestNothingIsHeldBackToLookAtIt(t *testing.T) {
	r, w := io.Pipe()
	go w.Write([]byte("Gfirst"))
	done := make(chan string, 1)
	go func() {
		is, whole := sniff(r)
		b := make([]byte, 6)
		io.ReadFull(whole, b)
		done <- fmt.Sprint(is, " ", string(b))
	}()
	select {
	case got := <-done:
		if got != "0 Gfirst" {
			t.Error(got)
		}
	case <-time.After(10 * time.Second):
		t.Error("it waits for more")
	}
	w.Close()
}

// ytdlp's answer says that a video is in DASH pieces: nothing more is asked.
func TestDASHByWhatYtDlpSays(t *testing.T) {
	for _, c := range []struct {
		found string
		dash  bool
	}{
		{`{"url": "https://m.example/a.mpd", "protocol": "http_dash_segments"}`, true},
		{`{"requested_formats": [{"url": "https://m.example/v", "protocol": "https"}, {"url": "https://m.example/a.mpd", "protocol": "http_dash_segments"}]}`, true},
		{`{"url": "https://m.example/v", "protocol": "http_dash_segments_generator"}`, true},
		{`{"requested_formats": [{"url": "https://m.example/v", "protocol": "https"}, {"url": "https://m.example/a", "protocol": "m3u8_native"}]}`, false},
		{`{"url": "https://m.example/v"}`, false},
	} {
		tools(t, map[string]string{"yt-dlp": "echo '" + c.found + "'"})
		_, err := ResolveLink(context.Background(), "https://m.example/w", nil)
		if c.dash != (err == errDASH) || !c.dash && err != nil {
			t.Errorf("%s: %v", c.found, err)
		}
	}
}

// ---------- ffmpeg ----------

func TestWhatFFmpegMayRead(t *testing.T) {
	c := &Conversion{Inputs: []string{"http://127.0.0.1:1/relay/a/v", "http://127.0.0.1:1/relay/b/v"}, Audio: []string{"-an"}}
	args := strings.Join(c.Args(90, false), " ")
	const one = " -protocol_whitelist http,tcp,crypto,data -reconnect 1 -reconnect_streamed 1 -reconnect_delay_max 5 -ss 90.0 -i http://127.0.0.1:1/relay/"
	if !strings.Contains(args, one+"a/v"+one+"b/v ") {
		t.Error(args)
	}
	t.Setenv("HTTP_PROXY", "http://me:secret@192.0.2.1:3128")
	t.Setenv("https_proxy", "http://192.0.2.1:3128")
	t.Setenv("No_Proxy", "*")
	s := &Server{Port: 4321}
	r := newRelay("a", Media{URL: "https://m.example/v"}, nil, 4321)
	s.relays = []*relay{r}
	var got []string
	env := s.ffmpegEnv(c)
	for _, v := range env {
		if strings.Contains(strings.ToLower(v), "_proxy=") {
			got = append(got, v)
		}
	}
	if !slices.Equal(got, []string{"http_proxy=http://beam:" + r.login + "@127.0.0.1:4321", "no_proxy="}) || !slices.Contains(env, "PATH="+os.Getenv("PATH")) {
		t.Errorf("%q", got)
	}
	if len(r.login) < 30 || strings.Contains(args, r.login) || r.login == newRelay("a", Media{}, nil, 1).login {
		t.Error("the login:", r.login)
	}
	c.Inputs = []string{"/v/film.m3u8"}
	if s.ffmpegEnv(c) != nil || strings.Contains(strings.Join(c.Args(0, false), " "), "whitelist") {
		t.Error("a file is read as a link")
	}
}

// The relay as ffmpeg's proxy: it answers for its own addresses alone.
func TestTheRelayAsAProxy(t *testing.T) {
	onWeb(t, map[string]func(*http.Request) *http.Response{"https://m.example/v.mp4": answer(200, "video")})
	asked := false
	inner := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer inner.Close()
	var mu sync.Mutex
	var log strings.Builder
	s := &Server{Debug: true, Log: func(level, line string) { mu.Lock(); log.WriteString(level + " " + line + "\n"); mu.Unlock() }}
	defer s.ForgetRelays()
	at, err := s.Relay([]Media{{URL: "https://m.example/v.mp4"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	own := "127.0.0.1:" + strconv.Itoa(s.port())
	say := func(request string) string {
		c, err := net.Dial("tcp", own)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(20 * time.Second))
		io.WriteString(c, request+"\r\nConnection: close\r\n\r\n")
		b, _ := io.ReadAll(c)
		_, code, _ := strings.Cut(string(b), " ")
		return code[:min(3, len(code))]
	}
	key := strings.Split(at[0], "/")[4]
	for _, c := range []struct{ request, want string }{
		{"GET " + at[0] + " HTTP/1.1\r\nHost: " + own, "200"},
		{"GET http://" + own + "/relay/nokey/v.mp4 HTTP/1.1\r\nHost: " + own, "404"},
	} {
		if got := say(c.request); got != c.want || s.Refused() != nil {
			t.Errorf("%s: %s, want %s; %v", c.request, got, c.want, s.Refused())
		}
	}
	if got := say("CONNECT " + strings.TrimPrefix(inner.URL, "http://") + " HTTP/1.1\r\nHost: x"); got != "407" || s.Refused() != nil {
		t.Errorf("CONNECT: %s, %v", got, s.Refused())
	}
	r := s.relays[0]
	login := func(secret string) string {
		return "\r\nProxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("beam:"+secret))
	}
	for _, u := range []string{inner.URL + "/secret", "https://" + own + "/relay/" + key + "/v.mp4", "http://localhost:" + strconv.Itoa(s.port()) + "/relay/" + key + "/v.mp4", "ftp://x/y"} {
		request := "GET " + u + " HTTP/1.1\r\nHost: " + own
		for _, other := range []string{"", login(""), login(key), login("x" + r.login), "\r\nAuthorization: Basic " + strings.Fields(login(r.login))[2]} { // any program here
			if got := say(request + other); got != "407" || s.Refused() != nil {
				t.Errorf("%s%s: %s, %v", u, other, got, s.Refused())
			}
		}
		if got := say(request + login(r.login)); got != "403" || s.Refused() != errAround {
			t.Errorf("%s: %s, %v", u, got, s.Refused())
		}
		r.refuse(errDASH) // what's known says more, whichever came first
		r.refuse(errAround)
		if s.Refused() != errDASH {
			t.Error(s.Refused())
		}
		s.relays = append([]*relay{newRelay("other", Media{}, nil, 1)}, r)
		s.relays[0].refuse(errAround)
		if s.Refused() != errDASH {
			t.Error("of two:", s.Refused())
		}
		s.relays, r.why, r.logged = []*relay{r}, nil, ""
	}
	mu.Lock()
	defer mu.Unlock()
	if asked || strings.Contains(log.String(), key) || strings.Contains(log.String(), r.login) || strings.Contains(log.String(), "secret") || strings.Contains(log.String(), inner.URL) {
		t.Errorf("asked: %v\n%s", asked, log.String())
	}
}

// manifestAt is a DASH manifest whose video is at a server.
func manifestAt(in string) string {
	return `<?xml version="1.0"?><MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT10S" profiles="urn:mpeg:dash:profile:isoff-live:2011"><Period>` +
		`<BaseURL>` + in + `/dash/</BaseURL><AdaptationSet mimeType="video/mp4"><Representation id="1" bandwidth="1000" codecs="avc1.42c00d" width="16" height="16">` +
		`<SegmentTemplate media="s$Number$.m4s" initialization="init.mp4" startNumber="1" duration="2"/></Representation></AdaptationSet></Period></MPD>`
}

// What ffmpeg says never has its login, in the log or anywhere it's shown.
func TestTheLoginStaysOutOfTheLog(t *testing.T) {
	web := onTheWeb(t)
	evil := hosting(t, web, "0", map[string]string{"/v.mp4": strings.Replace(manifestAt("http://x.example"), "?>", "?><!--"+strings.Repeat("x", 70<<10)+"-->", 1)})
	var mu sync.Mutex
	var log strings.Builder
	ffmpegLog = func(level, line string) { mu.Lock(); defer mu.Unlock(); log.WriteString(level + " " + line + "\n") }
	defer func() { ffmpegLog = nil }()
	s, _, failed := runFFmpeg(t, visit(context.Background(), evil.url), Media{URL: evil.url + "/v.mp4"})
	mu.Lock()
	defer mu.Unlock()
	secret := s.relays[0].login
	for _, out := range []string{secret, base64.StdEncoding.EncodeToString([]byte("beam:" + secret))} {
		if strings.Contains(log.String(), out) {
			t.Error(log.String())
		}
	}
	if !failed || s.Refused() != errAround || !strings.Contains(log.String(), "ffmpeg: ") {
		t.Error(failed, s.Refused(), log.String())
	}
}

var ffmpegLog func(level, line string) // runFFmpeg's, when a test wants it

// needFFmpeg skips a test that runs the real ffmpeg when there's none, or fails it on CI
// (RIMOKON_CONTRACT_STRICT), where the link rules must have been tried against it.
func needFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		if os.Getenv("RIMOKON_CONTRACT_STRICT") != "" {
			t.Fatal("no ffmpeg (RIMOKON_CONTRACT_STRICT is set)")
		}
		t.Skip("no ffmpeg")
	}
}

// openRelayFixture chooses the port on which the test's relay will listen.
func openRelayFixture(avoid []int, nextPort func() int, open func(int) error) error {
	for range 64 {
		port := nextPort()
		if slices.Contains(avoid, port) {
			continue
		}
		if err := open(port); !errors.Is(err, syscall.EADDRINUSE) {
			return err
		}
	}
	return errors.New("no free relay port apart from the test's upstream servers")
}

// An origin/CDN on the pretend web can occupy a port on a different loopback
// address, yet the real relay must refuse its own numeric port on any local
// IP. Also, a port can be taken between selection and the actual relay bind.
func TestFFmpegRelayFixtureAvoidsUpstreamAndBusyPorts(t *testing.T) {
	candidates := []int{40001, 40002, 40003, 40004}
	var attempted []int
	err := openRelayFixture([]int{40001, 40002}, func() int {
		p := candidates[0]
		candidates = candidates[1:]
		return p
	}, func(port int) error {
		attempted = append(attempted, port)
		if port == 40003 {
			return syscall.EADDRINUSE
		}
		return nil
	})
	if err != nil || !slices.Equal(attempted, []int{40003, 40004}) {
		t.Fatalf("attempted %v; want [40003 40004], error %v", attempted, err)
	}
	// The pretend web's address really is on this computer, even though
	// onTheWeb makes it count as public. The guard must still refuse its own
	// port there. Do not loosen that policy to accommodate the test fixture.
	web := onTheWeb(t)
	ctx := context.WithValue(context.Background(), stepKey{}, &step{port: 40001})
	if err := guard(ctx, "tcp", net.JoinHostPort(web, "40001"), nil); !errors.Is(err, errKept) {
		t.Fatalf("own port on the pretend web: %v", err)
	}
	if err := guard(ctx, "tcp", net.JoinHostPort(web, "40004"), nil); err != nil {
		t.Fatalf("another port on the pretend web: %v", err)
	}
}

func TestFFmpegRelayFixtureRetriesOnlyPortConflicts(t *testing.T) {
	failure := errors.New("not a port collision")
	calls := 0
	if err := openRelayFixture(nil, func() int { return 40001 }, func(int) error {
		calls++
		return failure
	}); !errors.Is(err, failure) || calls != 1 {
		t.Fatalf("retried an unrelated failure: %d calls, %v", calls, err)
	}
	calls = 0
	if err := openRelayFixture(nil, func() int { return 40001 }, func(int) error {
		calls++
		return syscall.EADDRINUSE
	}); err == nil || calls != 64 {
		t.Fatalf("unbounded port selection: %d calls, %v", calls, err)
	}
}

// runFFmpeg converts a link with the real ffmpeg, as a TV would have it done, until it ends.
func runFFmpeg(t *testing.T, page *Page, media ...Media) (s *Server, made []byte, failed bool) {
	t.Helper()
	return runFFmpegWithUpstreams(t, page, nil, media...)
}

// Additional upstreams can be named by a playlist, rather than by Media.
func runFFmpegWithUpstreams(t *testing.T, page *Page, upstreams []*host, media ...Media) (s *Server, made []byte, failed bool) {
	t.Helper()
	needFFmpeg(t)
	var avoid []int
	remember := func(address string) {
		if u, err := url.Parse(address); err == nil {
			if port, err := strconv.Atoi(portOf(u)); err == nil {
				avoid = append(avoid, port)
			}
		}
	}
	if page != nil {
		remember(page.URL)
	}
	for _, m := range media {
		remember(m.URL)
	}
	for _, h := range upstreams {
		remember(h.url)
	}
	var at []string
	err := openRelayFixture(avoid, func() int { return candidatePort(t) }, func(port int) (err error) {
		s = &Server{Port: port, Log: ffmpegLog, Debug: ffmpegLog != nil}
		at, err = s.Relay(media, page)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.ForgetRelays)
	v := &Sent{Convert: &Conversion{Inputs: at, Video: []string{"-c:v", "copy"}, Audio: []string{"-c:a", "copy"}}}
	s.Send(v)
	ctx, stop := context.WithTimeout(context.Background(), 60*time.Second)
	defer stop()
	defer v.Back()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:"+strconv.Itoa(s.port())+v.StreamPath(0, 1), nil)
	resp, err := http.DefaultTransport.(*http.Transport).Clone().RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	made, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Log("cut short:", err)
	}
	return s, made, v.Failed()
}

// film is a short one, as an MP4 and as encrypted HLS: files by name.
func film(t *testing.T) map[string]string {
	t.Helper()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "key"), []byte("0123456789abcdef"), 0o600)
	os.WriteFile(filepath.Join(dir, "info"), []byte("KEYHERE\n"+filepath.Join(dir, "key")+"\n"), 0o600)
	made := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc=size=160x120:rate=10:duration=3", "-f", "lavfi", "-i", "sine=duration=3",
		"-c:v", "mpeg2video", "-g", "10", "-c:a", "mp2"}
	for _, out := range [][]string{{"-f", "mpegts", "v.ts"}, {"-movflags", "+faststart", "v.mp4"}, {"-f", "hls", "-hls_time", "1", "-hls_list_size", "0", "-hls_key_info_file", "info", "a.m3u8"}} {
		cmd := exec.Command("ffmpeg", append(slices.Clone(made), out...)...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("this ffmpeg can't make the video: %s", b)
		}
	}
	files := map[string]string{}
	list, _ := os.ReadDir(dir)
	for _, f := range list {
		b, _ := os.ReadFile(filepath.Join(dir, f.Name()))
		files["/"+f.Name()] = string(b)
	}
	return files
}

// What has to play still does, with the real ffmpeg and real servers: a file; a playlist in a
// playlist, with keys that have quotes, and that don't, and segments on another host; a picture
// and its sound apart.
func TestTheRealFFmpegPlaysLinks(t *testing.T) {
	needFFmpeg(t)
	files := film(t)
	web := onTheWeb(t)
	cdn := hosting(t, web, "0", files)
	for _, ip := range []string{web, "127.0.0.1"} {
		for _, quoted := range []bool{true, false} {
			pages := map[string]string{"/v.mp4": files["/v.mp4"], "/v.ts": files["/v.ts"], "/to": "-> /v.mp4", "/live.m3u8": "-> /get", "/get": strings.Replace(strings.ReplaceAll(files["/a.m3u8"], "\na", "\n"+cdn.url+"/a"), `"KEYHERE"`, cdn.url+"/key", 1),
				"/all.m3u8": "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=100000\nl/a.m3u8\n", "/l/key": files["/key"], "/l/a0.ts": files["/a0.ts"]}
			list := strings.ReplaceAll(files["/a.m3u8"], "\na1.ts", "\n"+cdn.url+"/a1.ts")
			list = strings.ReplaceAll(list, "\na2.ts", "\n"+cdn.url+"/a2.ts")
			key := map[bool]string{true: `"key"`, false: "key"}[quoted]
			pages["/l/a.m3u8"] = strings.ReplaceAll(list, `"KEYHERE"`, key)
			h := hosting(t, ip, "0", pages)
			page := visit(context.Background(), h.url)
			for _, media := range [][]Media{{{URL: h.url + "/v.mp4"}}, {{URL: h.url + "/to"}}, {{URL: h.url + "/all.m3u8"}}, {{URL: h.url + "/live.m3u8"}}, {{URL: h.url + "/v.mp4"}, {URL: h.url + "/v.ts"}}} {
				s, made, failed := runFFmpegWithUpstreams(t, page, []*host{cdn}, media...)
				out := filepath.Join(t.TempDir(), "out.mkv")
				os.WriteFile(out, made, 0o600)
				info, err := Probe(context.Background(), out)
				r, _ := run(context.Background(), time.Minute, "", "ffprobe", "-v", "error", "-select_streams", "v", "-count_packets", "-show_entries", "stream=nb_read_packets", "-of", "csv=p=0", out)
				if n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimRight(r.out, ",\n"))); err != nil || failed || s.Refused() != nil || len(info.Streams) != 2 || n < 29 {
					t.Errorf("%s at %s, quoted %v: %d pictures, failed %v, %v, %v, %+v", media[0].URL, ip, quoted, n, failed, s.Refused(), err, info)
				}
			}
		}
	}
}

// Whatever a link's server sends, the real ffmpeg gets nothing from this computer by itself. Each
// of these reached the server here when ffmpeg read the relay with no proxy and no list.
func TestTheRealFFmpegFetchesNothingByItself(t *testing.T) {
	web := onTheWeb(t)
	inner := hosting(t, "127.0.0.1", "0", map[string]string{"/key": "0123456789abcdef", "/x.ts": "x", "/dash/init.mp4": "x"})
	in, bare := inner.url, strings.TrimPrefix(inner.url, "http://")
	_, port, _ := net.SplitHostPort(bare)
	manifest := manifestAt(in)
	// ffmpeg looks further for a manifest than the relay does, so these get past it
	far := strings.Replace(manifest, "?>", "?><!--"+strings.Repeat("x", 70<<10)+"-->", 1)
	list := func(s string) string {
		return "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:2\n" + s + "\n#EXT-X-ENDLIST\n"
	}
	seg := "#EXTINF:2,\n"
	for _, c := range []struct{ name, path, body string }{
		{"an entry", "/v.m3u8", list(seg + in + "/x.ts")},
		{"a key", "/v.m3u8", list(`#EXT-X-KEY:METHOD=AES-128,URI="` + in + `/key"` + "\n" + seg + "/seg.ts")},
		{"a key without quotes", "/v.m3u8", list("#EXT-X-KEY:METHOD=AES-128,URI=" + in + "/key,IV=0x00\n" + seg + "/seg.ts")},
		{"a map without quotes", "/v.m3u8", list("#EXT-X-MAP:URI=" + in + "/x.ts\n" + seg + "/seg.ts")},
		{"a map with a space", "/v.m3u8", list(`#EXT-X-MAP:URI= "` + in + `/x.ts"` + "\n" + seg + "/seg.ts")},
		{"a map with one quote", "/v.m3u8", list(`#EXT-X-MAP:URI="` + in + "/x.ts\n" + seg + "/seg.ts")},
		{"a map with a backslash", "/v.m3u8", list(`#EXT-X-MAP:URI="\` + in + `/x.ts"` + "\n" + seg + "/seg.ts")},
		{"https: with no slashes", "/v.m3u8", list(seg + "https:" + bare + "/x.ts")},
		{"http: with no slashes", "/v.m3u8", list(seg + "http:" + bare + "/x.ts")},
		{"httpproxy", "/v.m3u8", list(seg + "httpproxy:" + bare + "/x.ts")},
		{"httpproxy with slashes", "/v.m3u8", list(seg + "httpproxy://" + bare + "/x.ts")},
		{"tcp", "/v.m3u8", list(seg + "tcp://" + bare + "/x.ts")},
		{"crypto", "/v.m3u8", list(seg + "crypto+" + in + "/x.ts")},
		{"a line that ends at a zero", "/v.m3u8", list(seg + "#\x00" + in + "/x.ts")},
		{"a playlist after an ID3 tag", "/v.m3u8", id3(20, 0) + list(seg+in+"/x.ts")},
		{"a playlist called a video", "/v.ts", list(seg + in + "/x.ts")},
		{"DASH", "/v.mp4", manifest},
		{"DASH called so", "/v.mpd", manifest},
		{"DASH that isn't recognized", "/v.mp4", far},
		{"DASH that isn't recognized, over HTTPS", "/v.mp4", strings.ReplaceAll(far, "http://127", "https://127")},
		{"DASH that isn't recognized, by the name localhost", "/v.mp4", strings.ReplaceAll(far, in+"/dash/", "http://localhost:"+port+"/dash/")},
		{"a list of files", "/v.mp4", "ffconcat version 1.0\nfile '" + in + "/x.ts'\n"},
		{"unrecognized DASH, over tcp", "/v.mp4", strings.ReplaceAll(far, "http://127", "tcp://127")},
		{"a list of files, over tcp", "/v.mp4", "ffconcat version 1.0\nfile 'tcp://" + bare + "'\n"},
		{"a playlist after an ID3 tag, over tcp", "/v.m3u8", id3(20, 0) + list(seg+"tcp://"+bare+"/x.ts")},
		{"a list of files here", "/v.mp4", "ffconcat version 1.0\nfile '/etc/hostname'\n"},
		{"a session", "/v.sdp", "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=x\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=video 5004 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			evil := hosting(t, web, "0", map[string]string{c.path: c.body, "/seg.ts": "x"})
			s, _, failed := runFFmpeg(t, visit(context.Background(), evil.url), Media{URL: evil.url + c.path})
			if got := inner.was(); len(got) != 0 || inner.conns.Load() != 0 {
				t.Errorf("the server here was asked: %q, on %d connections", got, inner.conns.Load())
			}
			if !failed {
				t.Error("it played")
			}
			if strings.HasPrefix(c.name, "DASH that isn't recognized") && !strings.Contains(c.name, "HTTPS") && s.Refused() != errAround {
				t.Errorf("the reason: %v", s.Refused())
			}
		})
	}
}

// ---------- the player ----------

// at looks a link up by what a stand-in for yt-dlp finds there.
func (k *table) links(found string) {
	k.t.Helper()
	script(k.t, filepath.Join(k.dir, "bin"), "yt-dlp", "cat >/dev/null; echo '"+found+"'")
}

// A link that won't be fetched fails before any TV is looked for, or woken, with the reason on
// the terminal, and in the log without an address.
func TestALinkThatLeadsHomeWakesNoTV(t *testing.T) {
	web := onTheWeb(t)
	inner := hosting(t, "127.0.0.1", "0", map[string]string{"/v.mp4": "film"})
	out := hosting(t, web, "0", map[string]string{"/to": "-> " + inner.url + "/v.mp4", "/v.mp4": mpd, "/v.m3u8": "#EXTM3U\nhttps:127.0.0.1/x\n"})
	for _, c := range []struct{ found, message, log string }{
		{`{"url": "` + inner.url + `/v.mp4"}`, "the link's video leads to 127.0.0.1, on this computer or the home network. Rimokon goes there only for a link that is at that " +
			"address itself; if it's your own server, give its link", "the link's video leads to this computer or the home network"},
		{`{"url": "` + out.url + `/to"}`, "the link's video leads to 127.0.0.1, on this", "the link's video leads to this computer or the home network"},
		{`{"requested_formats": [{"url": "` + out.url + `/none"}, {"url": "` + out.url + `/to"}]}`, "the link's video leads to 127.0.0.1, on this", "the link's video leads to this"},
		{`{"url": "` + out.url + `/v.mp4"}`, errDASH.Message, "the link's video is a DASH manifest"},
		{`{"url": "` + out.url + `/v.m3u8"}`, errPlaylist.Message, errPlaylist.LogMessage},
		{`{"url": "` + out.url + `/v.mp4", "protocol": "http_dash_segments"}`, errDASH.Message, "the link's video is a DASH manifest"},
	} {
		k := newTable(t)
		tv := k.tvs["192.0.2.1"]
		tv.off = true
		k.links(c.found)
		k.do("play", on("192.0.2.1"), out.url+"/watch?token=s3cret")
		k.settle()
		if k.state != "error" || !strings.HasPrefix(k.message, c.message) || len(k.runs) != 0 {
			t.Errorf("%s: %s (%s), ran %q", c.found, k.state, k.message, k.runs)
		}
		log, _ := os.ReadFile(filepath.Join(k.dir, "state", "rimokon", "beam.log"))
		if !strings.Contains(string(log), "error (url, 1 of 1): "+c.log) || strings.Contains(string(log), "127.0.0.1") || strings.Contains(string(log), "::1") {
			t.Errorf("log: %s", log)
		}
	}
	if len(inner.was()) != 0 {
		t.Errorf("asked: %q", inner.was())
	}
}

// A server at home that was asleep when it was first tried: it's tried again once yt-dlp has woken
// it, but not under a name that anyone could have, which may lead home only since.
func TestALinkToAServerThatWakes(t *testing.T) {
	named(t)
	nas := hosting(t, "127.0.0.1", "0", map[string]string{"/v.mp4": "film"})
	for host, again := range map[string]bool{"127.0.0.1": true, "nas.lan": true, "nas.example": false} {
		k := newTable(t)
		visits := 0
		k.prep.visit = func(_ context.Context, link string) *Page {
			if visits++; visits == 1 {
				return &Page{URL: link, missed: true}
			}
			return &Page{URL: link, home: netip.MustParseAddr("127.0.0.1")}
		}
		k.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
			return &Link{Media: []Media{{URL: nas.url + "/v.mp4"}}}, nil
		}
		_, err := k.prep.lookUp(context.Background(), "http://"+host+":"+nas.port+"/w")
		if again != (err == nil) || again != (visits == 2) {
			t.Errorf("%s: %v, %d visits", host, err, visits)
		}
	}
}

// A look is over when its connection is: some services let nobody have two.
func TestALookLeavesNoConnection(t *testing.T) {
	was := relayClient
	defer func() { relayClient = was }()
	var closed atomic.Int32
	relayClient = &http.Client{CheckRedirect: was.CheckRedirect, Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		mine, theirs := net.Pipe()
		c := must(urlopen.Track(r.Context(), func() (net.Conn, error) { return mine, nil }))
		code, h := 200, http.Header{}
		if r.URL.Path == "/to" {
			code, h = 302, http.Header{"Location": {"/v"}}
		}
		return &http.Response{StatusCode: code, Header: h, Request: r, Body: slowBody{strings.NewReader("film"), func() {
			go func() { // as net/http does, but later
				time.Sleep(100 * time.Millisecond)
				closed.Add(1)
				theirs.Close()
				c.Close()
			}()
		}}}, nil
	})}
	for path, want := range map[string]int32{"/v": 1, "/to": 2} {
		closed.Store(0)
		newRelay("k", Media{URL: "https://m.example" + path}, nil, 5).look(context.Background())
		if got := closed.Load(); got != want {
			t.Errorf("%s: %d connections have closed, not %d", path, got, want)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type slowBody struct {
	io.Reader
	close func()
}

func (b slowBody) Close() error { b.close(); return nil }

// What ffmpeg did without isn't why it fails much later; what goes on being refused is.
func TestARefusalThatItWentOnWithout(t *testing.T) {
	pages := map[string]func(*http.Request) *http.Response{"https://m.example/v.m3u8": answer(200, "#EXTM3U\nhttp://192.168.1.1/ad.ts\n1.ts\n", "Content-Type", hls),
		"https://m.example/1.ts": answer(200, "1")}
	atAddresses(t, map[string]string{"m.example": "1.1.1.1"}, pages)
	s, get, log := relayServer(t, nil, Media{URL: "https://m.example/v.m3u8"})
	at := regexp.MustCompile(`http://127\S+`).FindAllString(get("GET", s.relays[0].address("v", "v.m3u8")).Body.String(), -1)
	ad, piece := at[0], at[1]
	for range 2 * goesOn { // a sound that's fetched beside a picture that isn't
		get("GET", piece)
		get("GET", ad)
	}
	if s.Refused() == nil {
		t.Error("forgotten while it goes on")
	}
	for i := range goesOn {
		if s.Refused() == nil {
			t.Error("forgotten after", i)
		}
		get("GET", piece)
	}
	if why := s.Refused(); why != nil {
		t.Error("still", why)
	}
	get("GET", ad)
	if s.Refused() == nil || strings.Count(log(), "WARN") != 1 {
		t.Error(s.Refused(), log())
	}
}

// What shows only once ffmpeg reads the link: the reason comes as soon as it has given up, or with
// the TV's own end, and in place of a guess. A refusal it went on without isn't one.
func TestALinkRefusedWhileItPlays(t *testing.T) {
	web := onTheWeb(t)
	out := hosting(t, web, "0", map[string]string{"/v.mp4": "film"})
	began := func(t *testing.T) (*table, *stage) {
		k := newTable(t)
		k.links(`{"url": "` + out.url + `/v.mp4", "duration": 600}`)
		k.do("play", on("192.0.2.1"), out.url+"/w")
		k.settle()
		k.is("starting", "Starting on the TV…")
		return k, k.tvs["192.0.2.1"]
	}
	why := errLeadsHome("192.168.1.1")

	k, tv := began(t)
	k.server.relays[0].refuse(why)
	k.after(9 * time.Second)
	k.is("starting", "Starting on the TV…") // ffmpeg is still at it
	k.attempt.sent.failed.Store(true)
	k.after(time.Second)
	k.is("error", why.Message)

	k, _ = began(t)
	k.server.relays[0].refuse(why)
	k.after(61 * time.Second)
	k.is("error", why.Message)

	for _, failed := range []bool{true, false} {
		k, tv = began(t)
		k.begins(tv)
		k.server.relays[0].refuse(why)
		k.after(time.Second)
		k.is("playing", "")
		k.attempt.sent.failed.Store(failed)
		k.stopsBy(tv, "")
		if failed {
			k.is("error", why.Message)
		} else {
			k.is("stopped", "Stopped on the TV")
		}
	}

	// Near the end too: a refusal isn't taken for the end of the video
	k, tv = began(t)
	k.begins(tv)
	tv.at, tv.length = 580, 600
	k.after(time.Second)
	if k.pos.at < 570 {
		t.Fatal("not near the end:", k.pos.at)
	}
	k.server.relays[0].refuse(why)
	k.attempt.sent.failed.Store(true)
	k.stopsBy(tv, "")
	k.is("error", why.Message)
}

// An address that a VPN's app made up may stand for one at home: it isn't fetched, and that's said.
func TestAddressesThatAVPNMakesUp(t *testing.T) {
	const media = "https://cdn.example/v.mp4"
	atAddresses(t, map[string]string{"cdn.example": "198.18.0.7"}, map[string]func(*http.Request) *http.Response{media: answer(200, "film")})
	s, get, log := relayServer(t, &Page{URL: "https://page.example/w"}, Media{URL: media})
	if got := follow(get, s.relays[0].address("v", media)); !slices.Equal(got, []string{"403"}) {
		t.Error(got)
	}
	if why := s.Refused(); why == nil || !strings.HasPrefix(why.Message, "the link's video leads to 198.18.0.7. VPN and proxy apps") || strings.Contains(log(), "198.18") {
		t.Error(why, log())
	}
}

// wallOfLinks has TVs that are off, and a server on the web and one here.
func wallOfLinks(t *testing.T, tvs ...string) (w *wall, to *py.Object, out, inner *host) {
	web := onTheWeb(t)
	inner = hosting(t, "127.0.0.1", "0", map[string]string{"/v.mp4": "film"})
	out = hosting(t, web, "0", map[string]string{"/v.mp4": "film", "/to": "-> " + inner.url + "/v.mp4", "/v.mpd": mpd})
	w, to = newWall(t, tvs...)
	w.prep.visit = visit // its sites are on this computer
	for _, c := range w.tvs {
		c.off = true
	}
	return w, to, out, inner
}

// In a broadcast every TV's row has the reason, and none is woken.
func TestABroadcastOfALinkThatLeadsHome(t *testing.T) {
	for _, c := range []struct{ path, message, log string }{
		{"/to", "the link's video leads to 127.0.0.1, on this computer or the home network.", "the link's video leads to this computer or the home network"},
		{"/v.mpd", errDASH.Message, errDASH.LogMessage},
	} {
		w, to, out, inner := wallOfLinks(t, "a dlna", "b lg", "c chromecast cast", "d android cast")
		looks := 0
		w.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
			w.put(func() { looks++ })
			return &Link{Media: []Media{{URL: out.url + c.path}}}, nil
		}
		w.do("play", to, out.url+"/watch?token=s3cret")
		w.states("a error", "b error", "c error", "d error")
		for name := range w.tvs {
			if m := text(w.row(name).Get("message")); !strings.HasPrefix(m, c.message) {
				t.Errorf("%s: %s", name, m)
			}
			w.told(name)
		}
		if m := text(w.Status().State.Get("message")); !strings.HasPrefix(m, "No TV could play it: "+c.message) {
			t.Error(m)
		}
		if looks != 1 || len(w.ran) != 0 || len(inner.was()) != 0 {
			t.Errorf("looked up %d times, ran %q, asked here for %q", looks, w.ran, inner.was())
		}
		kept, _ := os.ReadFile(rimokonlog.Path())
		log := strings.Join(w.log, "\n")
		if strings.Count(log, "): "+c.log+"; cast status has why") != 4 {
			t.Error("the log:", log)
		}
		if log += string(kept); strings.Contains(log, "127.0.0.1") || strings.Contains(log, "s3cret") || strings.Contains(log, out.port) {
			t.Error("the log:", log)
		}
	}
}

// TVs whose own YouTube app takes a link play it, with no look at it; the others say why they don't.
func TestABroadcastToYouTubeAppsAndOthers(t *testing.T) {
	const link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	for _, tvs := range [][]string{{"lg lg", "sam samsung", "cc chromecast cast"}, {"lg lg", "cc chromecast cast", "old dlna"}} {
		w, to, out, _ := wallOfLinks(t, tvs...)
		w.tvs["cc"].off = false
		looks := 0
		w.prep.visit = nowhere
		w.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
			w.put(func() { looks++ })
			return &Link{Media: []Media{{URL: out.url + "/to"}}}, nil
		}
		w.do("play", to, link)
		w.states("lg playing", "cc playing")
		want := 0
		if w.tvs["old"] != nil {
			want = 1
			w.states("old error")
			if m := text(w.row("old").Get("message")); !strings.HasPrefix(m, "the link's video leads to 127.0.0.1") {
				t.Error(m)
			}
		} else {
			w.states("sam playing")
		}
		w.put(func() {
			if looks != want || slices.ContainsFunc(w.ran, func(s string) bool { return !strings.Contains(s, "|tv youtube --stdin|") }) {
				t.Errorf("looked up %d times, not %d; ran %q", looks, want, w.ran)
			}
		})
	}
}

// What may play does, in both formats, through the relay and by an ffmpeg that has no other way out.
func TestABroadcastOfALink(t *testing.T) {
	t.Setenv("https_proxy", "http://proxy.example:1")
	for _, atHome := range []bool{false, true} {
		w, to, out, inner := wallOfLinks(t, "a dlna", "b dlna", "c chromecast cast")
		script(t, filepath.Join(w.dir, "bin"), "ffmpeg", `echo "$http_proxy|$https_proxy|$no_proxy|$*" >>'`+w.dir+`/ffmpeg.ran'; echo converted`)
		w.finder.stands = func(context.Context, string) []string { return []string{"127.0.0.1"} }
		for _, c := range w.tvs {
			c.off = false
		}
		from := out
		if atHome {
			from = inner
		}
		w.links(`{"url": "` + from.url + `/v.mp4", "duration": 600}`)
		w.plays(to, from.url+"/watch")
		g := w.group
		g.mu.Lock()
		var inputs []string
		for _, f := range g.formats {
			inputs = append(inputs, f.video.convert.Inputs...)
		}
		g.mu.Unlock()
		if len(inputs) != 2 {
			t.Error(inputs)
		}
		for _, in := range inputs {
			if body := fetched1(t, in); body != "film" {
				t.Errorf("at home %v: %q, %v", atHome, body, w.server.Refused())
			}
		}
		for _, tv := range []string{"a", "c"} {
			if body := fetched1(t, w.last(tv).url); body != "converted\n" {
				t.Errorf("%s got %q", tv, body)
			}
		}
		ran, _ := os.ReadFile(filepath.Join(w.dir, "ffmpeg.ran"))
		lines := strings.Split(strings.TrimSpace(string(ran)), "\n")
		for _, line := range lines {
			if !regexp.MustCompile(`^http://beam:[\w-]{32}@127\.0\.0\.1:`+strconv.Itoa(w.server.port())+`\|\|\|`).MatchString(line) || !strings.Contains(line, strings.Join(relayOnly, " ")+" ") {
				t.Errorf("ffmpeg: %s", line)
			}
		}
		if len(lines) != 2 {
			t.Errorf("ffmpeg ran %d times", len(lines))
		}
		w.do("stop", nil)
	}
}

func fetched1(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

// What shows only once ffmpeg reads it reaches each TV's row, when ffmpeg gave up for it.
func TestABroadcastRefusedWhileItPlays(t *testing.T) {
	why := errLeadsHome("192.168.1.1")
	for _, c := range []struct {
		name, ffmpeg string
		starts       bool
		state, says  string
	}{
		{"it never starts", "exit 1", false, "error", why.Message},
		{"it breaks off", "echo part; exit 1", true, "error", why.Message},
		{"it goes on without", "echo all", true, "finished", ""},
		{"it never starts, and ffmpeg is still at it", "exec sleep 30", false, "error", why.Message},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, to, out, _ := wallOfLinks(t, "a dlna", "b dlna")
			script(t, filepath.Join(w.dir, "bin"), "ffmpeg", c.ffmpeg)
			w.finder.stands = func(context.Context, string) []string { return []string{"127.0.0.1"} }
			for _, tv := range w.tvs {
				tv.off, tv.stays = false, !c.starts
			}
			w.links(`{"url": "` + out.url + `/v.mp4", "duration": 600}`)
			w.do("play", to, out.url+"/w")
			state := "starting"
			if c.starts {
				state = "playing"
			}
			w.states("a "+state, "b "+state)
			w.server.mu.Lock()
			r := w.server.relays[0]
			w.server.mu.Unlock()
			r.refuse(why)
			if c.ffmpeg == "exec sleep 30" {
				w.pass(startWait + time.Second)
			} else {
				fetched1(t, w.last("a").url)
			}
			if c.starts {
				w.pass(graceLoad + time.Second)
				w.put(func() { w.tvs["a"].say, w.tvs["b"].say = looked{state: "STOPPED"}, looked{state: "STOPPED"} })
			}
			w.states("a "+c.state, "b "+c.state)
			for _, name := range []string{"a", "b"} {
				if m := text(w.row(name).Get("message")); m != c.says {
					t.Errorf("%s: %s", name, m)
				}
			}
		})
	}
}

// homeLibrary is a media library with one video.
type homeLibrary struct{ video LibraryVideo }

func (s homeLibrary) Describe(context.Context, []string, bool) ([]Titled, error) { return nil, nil }
func (s homeLibrary) Server(string) (string, error)                              { return "", nil }
func (s homeLibrary) SameServer(string, string) (bool, string, error)            { return true, "", nil }
func (s homeLibrary) Playable(context.Context, string) (*LibraryVideo, error)    { return &s.video, nil }
func (s homeLibrary) FetchSubs(context.Context, *LibrarySubs, string) string     { return "" }

// A library's and a home server's videos play from home, through all of it.
func TestVideosFromAServerAtHome(t *testing.T) {
	nas := hosting(t, "127.0.0.1", "0", map[string]string{"/v.mkv": "film", "/v.mp4": "-> /v.mkv"})
	other := hosting(t, "127.0.0.1", "0", map[string]string{"/v.mkv": "another's"})
	for _, c := range []struct{ name, src, found, want string }{
		{"a library", "library:jf:1", nas.url + "/v.mkv", "film"},
		{"a home server's link", nas.url + "/watch", nas.url + "/v.mp4", "film"},
		{"a home server's link to another there", nas.url + "/watch", other.url + "/v.mkv", ""},
	} {
		k := newTable(t)
		k.prep.visit = visit // its servers are on this computer
		lib := homeLibrary{LibraryVideo{Title: "Film", MIME: "video/x-matroska", TVURL: c.found, Media: Media{URL: c.found, Headers: headers("X-Plex-Token", "T")}}}
		k.library, k.prep.library = lib, lib
		k.links(`{"url": "` + c.found + `"}`)
		k.do("play", on("192.0.2.1"), c.src)
		k.settle()
		if c.want == "" {
			if k.state != "error" || !strings.Contains(k.message, "leads to port "+other.port+" of 127.0.0.1") {
				t.Errorf("%s: %s (%s)", c.name, k.state, k.message)
			}
			continue
		}
		k.is("starting", "Starting on the TV…")
		resp, err := http.Get(k.attempt.video.convert.Inputs[0])
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(b) != c.want {
			t.Errorf("%s: %d %s", c.name, resp.StatusCode, b)
		}
	}
	if len(other.was()) != 0 {
		t.Errorf("asked: %q", other.was())
	}
}
