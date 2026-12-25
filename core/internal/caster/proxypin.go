package caster

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"time"
)

// Through the user's proxy, the relay asks for the address it checked (leadsHome), not for the
// name, which the proxy would look up again: by then a name's answer may be at home (DNS
// rebinding, #358). The server still gets the name, in its Host header and, over HTTPS, in the
// TLS handshake, whose certificate has to be for it.

// pinnedClient is relayClient, through proxy to the address pin for a request whose URL has that
// address in place of name. An HTTP or HTTPS proxy is asked to CONNECT there, for HTTPS and plain
// HTTP alike: a proxy given a plain request would send the address as its Host header, where the
// server wants the name. A SOCKS proxy is given the address as it is.
func pinnedClient(proxy *url.URL, pin netip.AddrPort, scheme, name string) *http.Client {
	t, ok := relayClient.Transport.(*http.Transport)
	if !ok {
		return relayClient
	}
	t = t.Clone()
	if scheme == "https" {
		cfg := &tls.Config{}
		if t.TLSClientConfig != nil {
			cfg = t.TLSClientConfig.Clone()
		}
		cfg.ServerName = name
		t.TLSClientConfig = cfg
	}
	if proxy.Scheme == "http" || proxy.Scheme == "https" {
		dial := t.DialContext
		t.Proxy = nil
		t.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return tunnel(ctx, dial, t.TLSClientConfig, proxy, pin)
		}
	}
	c := *relayClient
	c.Transport = t
	return &c
}

// tunnel connects to proxy, and asks it to CONNECT to the address to.
func tunnel(ctx context.Context, dial func(context.Context, string, string) (net.Conn, error), tlsConf *tls.Config,
	proxy *url.URL, to netip.AddrPort) (net.Conn, error) {
	port := proxy.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[proxy.Scheme]
	}
	c, err := dial(ctx, "tcp", net.JoinHostPort(proxy.Hostname(), port))
	if err != nil {
		return nil, err
	}
	if proxy.Scheme == "https" {
		cfg := &tls.Config{}
		if tlsConf != nil {
			cfg = tlsConf.Clone()
		}
		cfg.ServerName = proxy.Hostname()
		tc := tls.Client(c, cfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			c.Close()
			return nil, err
		}
		c = tc
	}
	if d, ok := ctx.Deadline(); ok {
		c.SetDeadline(d)
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: to.String()}, Host: to.String(), Header: http.Header{}}
	if u := proxy.User; u != nil {
		pass, _ := u.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.Username()+":"+pass)))
	}
	r := bufio.NewReader(c)
	resp, err := func() (*http.Response, error) {
		if err := req.Write(c); err != nil {
			return nil, err
		}
		return http.ReadResponse(r, req)
	}()
	if err != nil {
		c.Close()
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		c.Close()
		return nil, &tunnelRefused{to: to, status: resp.StatusCode, proxy: proxy.Host, sentPassword: proxy.User != nil}
	}
	c.SetDeadline(time.Time{})
	if r.Buffered() > 0 { // nothing comes before the request: a proxy that sent more isn't one to trust
		c.Close()
		return nil, fmt.Errorf("the proxy said more than that it connected to %s", to)
	}
	return c, nil
}

// tunnelRefused is a proxy's no to a CONNECT.
type tunnelRefused struct {
	to           netip.AddrPort
	status       int
	proxy        string // its host and port, for the setting the user is told to write
	sentPassword bool   // the proxy's setting had a user name, so a 407 refused that one
}

func (e *tunnelRefused) Error() string {
	return "the proxy answered " + strconv.Itoa(e.status) + " to CONNECT " + e.to.String()
}

// why is what the user is told: some proxies connect to names only, or to port 443 only. For a
// name this computer's DNS answers, the proxy gets the address whatever the settings say, so the
// way past such a proxy is around it, where the relay checks each connection itself.
//
// A 407 is the proxy wanting a user name and password, or other ones: NO_PROXY isn't the way there.
func (e *tunnelRefused) why(host string) *Error {
	if e.status == http.StatusProxyAuthRequired {
		if e.sentPassword {
			return &Error{"the proxy didn't take the user name and password in its setting (it answered 407). " +
				"Check them in https_proxy or http_proxy, then run: cast quit", "the proxy didn't take its password"}
		}
		return &Error{"the proxy wants a user name and password (it answered 407): put them in its setting, as http://user:password@" +
			e.proxy + " in https_proxy or http_proxy, then run: cast quit", "the proxy wants a password"}
	}
	return &Error{"the proxy wouldn't connect to " + e.to.String() + " for " + host + " (it answered " + strconv.Itoa(e.status) + "). " +
		"Rimokon gives the proxy the address it checked, not the name, which the proxy would look up again and might find at home. " +
		"If " + host + " can be reached without the proxy, add it to NO_PROXY, then run: cast quit",
		"the proxy wouldn't connect to the address Rimokon checked"}
}
