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
func TestARebindingNameThroughAProxy(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "rebind.example" {
			http.Error(w, "host "+r.Host, http.StatusBadRequest)
			return
		}
		io.WriteString(w, "by proxy")
	}))
	defer origin.Close()
	d := rebound(t)
	connected := aProxy(t, d.lookup, origin)
	s, get, _ := relayServer(t, &Page{URL: "http://page.example/w"}, Media{URL: "http://rebind.example/v.mp4"})
	got := follow(get, s.relays[0].address("v", "v.mp4"))
	if want := []string{"by proxy"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if to, want := connected(), []string{"93.184.216.34:80"}; !slices.Equal(to, want) {
		t.Errorf("the proxy connected to %q, want %q", to, want)
	}
}

// HTTPS: a CONNECT to the address checked, and a TLS handshake for the name, whose certificate
// the server there has to show.
func TestARebindingNameThroughAProxyOverHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.TLS == nil || r.TLS.ServerName != "example.com" {
			http.Error(w, "host "+r.Host, http.StatusBadRequest)
			return
		}
		io.WriteString(w, "film")
	}))
	defer srv.Close()
	was := relayClient
	t.Cleanup(func() { relayClient = was })
	tr := was.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: x509.NewCertPool()} // (httptest's certificate is for example.com)
	tr.TLSClientConfig.RootCAs.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	relayClient = &http.Client{Transport: tr, CheckRedirect: was.CheckRedirect}
	d := rebound(t)
	connected := aProxy(t, d.lookup, srv)
	s, get, _ := relayServer(t, &Page{URL: "http://page.example/w"}, Media{URL: "https://example.com/v.mp4"})
	got := follow(get, s.relays[0].address("v", "v.mp4"))
	if want := []string{"film"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if to, want := connected(), []string{"93.184.216.34:443"}; !slices.Equal(to, want) {
		t.Errorf("the proxy connected to %q, want %q", to, want)
	}
}

// Where there's no address to give the proxy (the DNS has no such name, or a VPN or proxy app
// made up its address), it isn't fetched, unless the user says that the proxy looks names up
// itself (CAST_PROXY_DNS=1: a company's proxy, split DNS). Then the proxy is given the name, as
// before #358, and an address at home is still refused.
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
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	t.Cleanup(func() { lookupIP = was })
	for _, says := range []string{"", "1"} {
		t.Setenv("CAST_PROXY_DNS", says)
		for _, name := range []string{"unknown.example", "faked.example", "home.example"} {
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
			if !byName && (why == nil || name != "home.example" && !strings.Contains(why.Message, "CAST_PROXY_DNS=1")) {
				t.Errorf("CAST_PROXY_DNS=%q, %s: refused with %v", says, name, why)
			}
		}
	}
}

// The CONNECT itself: with the proxy's user and password when it has them; a proxy's no is one the
// user is told how to get past, and a proxy that says more than yes isn't used.
func TestATunnel(t *testing.T) {
	to := netip.MustParseAddrPort("93.184.216.34:80")
	for _, c := range []struct {
		name, answer string
		ok           bool
		refused      int
	}{
		{"yes", "HTTP/1.1 200 Connection established\r\n\r\n", true, 0},
		{"no", "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n", false, 403},
		{"more", "HTTP/1.1 200 OK\r\n\r\nHTTP/1.1 200 OK\r\n\r\n", false, 0},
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
		conn, err := tunnel(t.Context(), (&net.Dialer{}).DialContext, nil, proxy, to)
		var refused *tunnelRefused
		switch {
		case c.ok && err != nil, !c.ok && err == nil:
			t.Errorf("%s: %v", c.name, err)
		case c.refused != 0 && (!errors.As(err, &refused) || refused.status != c.refused ||
			!strings.Contains(refused.why("x.example").Message, "CAST_PROXY_DNS=1")):
			t.Errorf("%s: %v", c.name, err)
		}
		if conn != nil {
			conn.Close()
		}
		r := <-got
		if r.Method != http.MethodConnect || r.Host != "93.184.216.34:80" || r.Header.Get("Proxy-Authorization") != "Basic bWU6c2VjcmV0" {
			t.Errorf("%s: the proxy was asked %s %s, %q", c.name, r.Method, r.Host, r.Header)
		}
		l.Close()
	}
}
