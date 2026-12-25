package caster

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Through the user's proxy, the address the relay checked is the one the proxy connects to
// (#358). A name's answer can change between Beam's look-up and the proxy's own (DNS
// rebinding): first a public address, then one at home. So the proxy isn't given the name to
// look up again: a plain HTTP request goes to the address, with the name in its Host header,
// and HTTPS is a CONNECT to the address, with the name in the TLS handshake (SNI) and its
// certificate checked for it.

// rebinding is a DNS that answers each name with a public address the first time it's asked,
// and with one at home after that, as a name whose owner rebinds it does.
type rebinding struct {
	mu    sync.Mutex
	asked map[string]int
}

func (d *rebinding) lookup(_ context.Context, host string) ([]netip.Addr, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked[host]++
	if d.asked[host] == 1 {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	return []netip.Addr{netip.MustParseAddr("192.168.1.7")}, nil
}

// aProxy is the user's proxy, which looks a name up with the same DNS, as a proxy does: where it
// connected (an address), for each request. A CONNECT goes on to tunnel, to origin when there's
// one; a plain request is answered "by proxy".
func aProxy(t *testing.T, dns func(context.Context, string) ([]netip.Addr, error), origin *httptest.Server) (connected func() []string) {
	t.Helper()
	var mu sync.Mutex
	var to []string
	where := func(hostport string) {
		host, port, err := net.SplitHostPort(hostport)
		if err != nil {
			host, port = hostport, "80"
		}
		if _, err := netip.ParseAddr(host); err != nil {
			ips, _ := dns(context.Background(), host)
			if len(ips) == 0 {
				host = "nowhere"
			} else {
				host = ips[0].String()
			}
		}
		mu.Lock()
		to = append(to, net.JoinHostPort(host, port))
		mu.Unlock()
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			where(r.URL.Host)
			if _, err := netip.ParseAddr(strings.Trim(r.Host, "[]")); err == nil || !strings.HasSuffix(r.Host, ".example") {
				http.Error(w, "the Host header is "+r.Host, http.StatusBadRequest) // not the name
				return
			}
			io.WriteString(w, "by proxy")
			return
		}
		where(r.Host)
		if origin == nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		out, err := net.Dial("tcp", origin.Listener.Addr().String())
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
		if n := rw.Reader.Buffered(); n > 0 {
			b, _ := rw.Reader.Peek(n)
			out.Write(b)
		}
		go io.Copy(out, bufio.NewReader(in))
		io.Copy(in, out)
	}))
	t.Cleanup(proxy.Close)
	was := proxyOf
	proxyOf = func(*http.Request) (*url.URL, error) { return url.Parse(proxy.URL) }
	t.Cleanup(func() { proxyOf = was })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(to)
	}
}

func rebound(t *testing.T) *rebinding {
	d := &rebinding{asked: map[string]int{}}
	was := lookupIP
	lookupIP = d.lookup
	t.Cleanup(func() { lookupIP = was })
	return d
}

// Plain HTTP: a CONNECT to the address checked too, and the request through it says the name in
// its Host header. (A plain request to a proxy for the address would have it send the address.)
// CAST_PROXY_DNS=1 changes nothing for a name this computer's DNS answers: it's for names that
// only the proxy knows.
func TestARebindingNameThroughAProxy(t *testing.T) {
	origin := byName(t)
	for _, says := range []string{"", "1"} {
		t.Setenv("CAST_PROXY_DNS", says)
		d := rebound(t)
		connected := aProxy(t, d.lookup, origin)
		s, get, _ := relayServer(t, &Page{URL: "http://page.example/w"}, Media{URL: "http://rebind.example/v.mp4"})
		got := follow(get, s.relays[0].address("v", "v.mp4"))
		if want := []string{"by proxy"}; !slices.Equal(got, want) {
			t.Errorf("CAST_PROXY_DNS=%q: %q, want %q", says, got, want)
		}
		if to, want := connected(), []string{"93.184.216.34:80"}; !slices.Equal(to, want) {
			t.Errorf("CAST_PROXY_DNS=%q: the proxy connected to %q, want %q", says, to, want)
		}
	}
}

// byName is the server the proxy connects to, which answers a request for rebind.example.
func byName(t *testing.T) *httptest.Server {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "rebind.example" {
			http.Error(w, "host "+r.Host, http.StatusBadRequest)
			return
		}
		io.WriteString(w, "by proxy")
	}))
	t.Cleanup(origin.Close)
	return origin
}

// HTTPS: a CONNECT to the address checked, and a TLS handshake for the name, whose certificate
// the server there has to show: one for another name, or that nobody trusts, gets nothing.
func TestARebindingNameThroughAProxyOverHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.Host != r.TLS.ServerName {
			http.Error(w, "host "+r.Host, http.StatusBadRequest)
			return
		}
		io.WriteString(w, "film")
	}))
	defer srv.Close()
	for _, c := range []struct {
		name, media string
		trusted     bool // httptest's certificate, for example.com
		want        string
	}{
		{"its own", "https://example.com/v.mp4", true, "film"},
		{"another name's", "https://rebind.example/v.mp4", true, "502"},
		{"nobody's", "https://example.com/v.mp4", false, "502"},
	} {
		was := relayClient
		tr := was.Transport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{RootCAs: x509.NewCertPool()}
		if c.trusted {
			tr.TLSClientConfig.RootCAs.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
		}
		relayClient = &http.Client{Transport: tr, CheckRedirect: was.CheckRedirect}
		d := rebound(t)
		connected := aProxy(t, d.lookup, srv)
		s, get, _ := relayServer(t, &Page{URL: "http://page.example/w"}, Media{URL: c.media})
		got := follow(get, s.relays[0].address("v", "v.mp4"))
		relayClient = was
		if want := []string{c.want}; !slices.Equal(got, want) {
			t.Errorf("%s certificate: %q, want %q", c.name, got, want)
		}
		if to, want := connected(), []string{"93.184.216.34:443"}; !slices.Equal(to, want) {
			t.Errorf("%s certificate: the proxy connected to %q, want %q", c.name, to, want)
		}
	}
}

// A SOCKS proxy is given the address checked, as it is; and NO_PROXY, which the relay judges by
// the name, isn't judged again against the address put in for it (a NO_PROXY that has the
// address would send it around the proxy, to wherever this computer's own route goes).
func TestARebindingNameThroughASOCKSProxy(t *testing.T) {
	origin := byName(t)
	for _, c := range []struct {
		kind         string
		noProxyHasIt bool
	}{{"socks5", false}, {"socks5", true}, {"http", true}} {
		d := rebound(t)
		var connected func() []string
		if c.kind == "socks5" {
			connected = aSOCKSProxy(t, origin)
		} else {
			connected = aProxy(t, d.lookup, origin)
		}
		if c.noProxyHasIt {
			via := proxyOf
			proxyOf = func(r *http.Request) (*url.URL, error) {
				if _, err := netip.ParseAddr(r.URL.Hostname()); err == nil {
					return nil, nil
				}
				return via(r)
			}
		}
		s, get, _ := relayServer(t, &Page{URL: "http://page.example/w"}, Media{URL: "http://rebind.example/v.mp4"})
		got := follow(get, s.relays[0].address("v", "v.mp4"))
		if want := []string{"by proxy"}; !slices.Equal(got, want) {
			t.Errorf("%s, NO_PROXY has the address %v: %q, want %q", c.kind, c.noProxyHasIt, got, want)
		}
		if to, want := connected(), []string{"93.184.216.34:80"}; !slices.Equal(to, want) {
			t.Errorf("%s, NO_PROXY has the address %v: the proxy connected to %q, want %q", c.kind, c.noProxyHasIt, to, want)
		}
	}
}

// aSOCKSProxy is a SOCKS5 proxy, which takes no password: where it was asked to connect, for each
// connection, as it was given (a name or an address). Each goes to origin.
func aSOCKSProxy(t *testing.T, origin *httptest.Server) (connected func() []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var to []string
	serve := func(c net.Conn) {
		defer c.Close()
		r := bufio.NewReader(c)
		read := func(n int) []byte {
			b := make([]byte, n)
			if _, err := io.ReadFull(r, b); err != nil {
				return nil
			}
			return b
		}
		hello := read(2)
		if hello == nil || hello[0] != 5 || read(int(hello[1])) == nil {
			return
		}
		c.Write([]byte{5, 0})
		req := read(4)
		if req == nil || req[1] != 1 {
			return
		}
		var host string
		switch req[3] {
		case 1:
			host = netip.AddrFrom4([4]byte(read(4))).String()
		case 4:
			host = netip.AddrFrom16([16]byte(read(16))).String()
		case 3:
			host = string(read(int(read(1)[0])))
		}
		port := read(2)
		mu.Lock()
		to = append(to, net.JoinHostPort(host, strconv.Itoa(int(port[0])<<8|int(port[1]))))
		mu.Unlock()
		out, err := net.Dial("tcp", origin.Listener.Addr().String())
		if err != nil {
			c.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
		defer out.Close()
		c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		go io.Copy(out, r)
		io.Copy(c, out)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	was := proxyOf
	proxyOf = func(*http.Request) (*url.URL, error) { return url.Parse("socks5://" + l.Addr().String()) }
	t.Cleanup(func() { proxyOf = was })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(to)
	}
}

// Where there's no address to give the proxy (the DNS has no such name, fails to answer, or a
// VPN or proxy app made up its address), it isn't fetched, unless the user says that the proxy
// looks names up itself (CAST_PROXY_DNS=1: a company's proxy, split DNS, a network where only
// the proxy resolves names, #434). Then the proxy is given the name, as before #358, and an
// address at home is still refused.
func TestANameOnlyTheProxyKnows(t *testing.T) {
	answers := map[string][]netip.Addr{
		"faked.example": {netip.MustParseAddr("198.18.0.5")},
		"home.example":  {netip.MustParseAddr("192.168.1.7")},
	}
	was := lookupIP
	lookupIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		if ips, ok := answers[host]; ok {
			return ips, nil
		}
		if host == "failing.example" { // no resolver to ask, or one that can't answer
			return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	t.Cleanup(func() { lookupIP = was })
	for _, says := range []string{"", "1"} {
		t.Setenv("CAST_PROXY_DNS", says)
		for _, name := range []string{"unknown.example", "faked.example", "failing.example", "home.example"} {
			connected := aProxy(t, func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil // the proxy's DNS knows it
			}, nil)
			media := "http://" + name + "/v.mp4"
			s, get, _ := relayServer(t, &Page{URL: "http://page.example/w"}, Media{URL: media})
			got := follow(get, s.relays[0].address("v", "v.mp4"))
			byName := says == "1" && name != "home.example"
			if want := map[bool]string{true: "by proxy", false: "403"}[byName]; !slices.Equal(got, []string{want}) {
				t.Errorf("CAST_PROXY_DNS=%q, %s: %q, want %q", says, name, got, want)
			}
			if to := connected(); (len(to) > 0) != byName {
				t.Errorf("CAST_PROXY_DNS=%q, %s: the proxy connected to %q", says, name, to)
			}
			why := s.Refused()
			if !byName && (why == nil || name != "home.example" && !strings.Contains(why.Message, "set proxy_dns = true in [cast] in Rimokon's config.toml, then run: cast quit")) {
				t.Errorf("CAST_PROXY_DNS=%q, %s: refused with %v", says, name, why)
			}
			if !byName && name == "failing.example" && why != nil && !strings.Contains(why.Message, "NO_PROXY") {
				t.Errorf("CAST_PROXY_DNS=%q, %s: refused with %q: the host around the proxy is a way too", says, name, why.Message)
			}
			if madeUp := "made-up addresses"; !byName && why != nil && strings.Contains(why.Message, madeUp) != (name == "faked.example") {
				t.Errorf("CAST_PROXY_DNS=%q, %s: refused with %q: %q only for a made-up address", says, name, why.Message, madeUp)
			}
		}
	}
}

// The CONNECT itself: with the proxy's user and password when it has them; a proxy's no is one the
// user is told how to get past (the host around the proxy: CAST_PROXY_DNS doesn't give the proxy
// a name this computer's DNS answers), or, for a 407, that it wants a user name and password
// (or other ones); and a proxy that says more than yes isn't used.
func TestATunnel(t *testing.T) {
	to := netip.MustParseAddrPort("93.184.216.34:80")
	const password = "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"p\"\r\nContent-Length: 0\r\n\r\n"
	for _, c := range []struct {
		name, answer string
		ok           bool
		refused      int
		anonymous    bool   // the proxy's setting has no user name or password
		says         string // what the user is told, for a no
	}{
		{"yes", "HTTP/1.1 200 Connection established\r\n\r\n", true, 0, false, ""},
		{"no", "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n", false, 403, false, "add it to NO_PROXY"},
		{"a password wanted", password, false, 407, true, "the proxy wants a user name and password (it answered 407): put them in its setting, as http://user:password@"},
		{"another password wanted", password, false, 407, false, "the proxy didn't take the user name and password in its setting (it answered 407)"},
		{"more", "HTTP/1.1 200 OK\r\n\r\nHTTP/1.1 200 OK\r\n\r\n", false, 0, false, ""},
	} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan *http.Request, 1)
		go func() {
			c2, err := l.Accept()
			if err != nil {
				return
			}
			defer c2.Close()
			r, err := http.ReadRequest(bufio.NewReader(c2))
			if err != nil {
				return
			}
			got <- r
			io.WriteString(c2, c.answer)
			io.Copy(io.Discard, c2)
		}()
		proxy := &url.URL{Scheme: "http", User: url.UserPassword("me", "secret"), Host: l.Addr().String()}
		if c.anonymous {
			proxy.User = nil
		}
		conn, err := tunnel(t.Context(), (&net.Dialer{}).DialContext, nil, proxy, to)
		var refused *tunnelRefused
		switch {
		case c.ok && err != nil, !c.ok && err == nil:
			t.Errorf("%s: %v", c.name, err)
		case c.refused != 0 && (!errors.As(err, &refused) || refused.status != c.refused):
			t.Errorf("%s: %v", c.name, err)
		case c.refused != 0:
			if why := refused.why("x.example").Message; !strings.Contains(why, c.says) || (strings.Contains(why, "CAST_PROXY_DNS") || strings.Contains(why, "proxy_dns = true")) ||
				strings.Contains(why, "NO_PROXY") == (c.refused == 407) || strings.Contains(why, "secret") {
				t.Errorf("%s: told %q", c.name, why)
			}
		}
		if conn != nil {
			conn.Close()
		}
		r := <-got
		if r.Method != http.MethodConnect || r.Host != "93.184.216.34:80" ||
			r.Header.Get("Proxy-Authorization") != map[bool]string{false: "Basic bWU6c2VjcmV0", true: ""}[c.anonymous] {
			t.Errorf("%s: the proxy was asked %s %s, %q", c.name, r.Method, r.Host, r.Header)
		}
		l.Close()
	}
}
