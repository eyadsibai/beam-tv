// Package netdial connects to a device by its address or by any name this computer knows.
//
// Releases are built without cgo. On Linux, Go then resolves names itself, from /etc/hosts
// and DNS servers alone: a name from mDNS (den.local), systemd-resolved or any other source
// in /etc/nsswitch.conf isn't found, where the Python tools had it from the C library. So
// in such a build a name Go can't resolve is looked up with getent, which asks the C
// library. Any other build already does (Go's net asks the system on macOS, cgo or not),
// and an IP address is never looked up, nor is one written as only the C library reads it
// (127.1, 2130706433): every build reads those here, as even with cgo Go mostly resolves
// names by itself, and it takes neither.
//
// Every driver dials through here: net.Dialer, tls.Dialer and net.DefaultResolver used
// directly would miss those names in a release only.
package netdial

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

// asksGetent is whether this build needs getent (a var, so tests can have it either way).
var asksGetent = goOnly

// Dialer is net.Dialer, with the names only the system knows.
type Dialer struct {
	Timeout   time.Duration // for the lookup and the connection together; 0 is the context's alone
	LocalAddr net.Addr      // optional source address, as in net.Dialer
	// ControlContext is net.Dialer's: asked about each address as it's about to be connected to,
	// however it was found. An error from it, and the next is tried.
	ControlContext func(ctx context.Context, network, address string, c syscall.RawConn) error
}

// DialContext connects to addr, as net.Dialer's does.
func (d Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := d.dial(ctx, network, addr)
	if limit, ok := ctx.Value(limitKey{}).(time.Duration); ok && err == nil {
		AnsweredWithin(c, limit) // one that can't be limited is used all the same
	}
	return c, err
}

func (d Dialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	plain := net.Dialer{Timeout: d.Timeout, LocalAddr: d.LocalAddr, ControlContext: d.ControlContext}
	if demo := demomode.Active(); demo != nil {
		// Bypass numeric aliases and all name resolution in a demo child.
		if (network != "tcp" && network != "tcp4") || !demo.AllowsTCP(addr) {
			return nil, demomode.ErrOutside
		}
		if d.LocalAddr != nil {
			local, ok := d.LocalAddr.(*net.TCPAddr)
			if !ok || local == nil || (len(local.IP) != 0 && !local.IP.IsLoopback()) {
				return nil, demomode.ErrOutside
			}
		}
		return plain.DialContext(ctx, "tcp4", addr)
	}
	switch network {
	case "unix", "unixgram", "unixpacket": // these addresses are paths, even with a colon
		return plain.DialContext(ctx, network, addr)
	}
	addr = numeric(addr)
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !mayNeedSystem(host) {
		return plain.DialContext(ctx, network, addr)
	}
	if d.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.Timeout)
		defer cancel()
	}
	conn, err := either(ctx, host, func(ctx context.Context) (net.Conn, error) {
		return plain.DialContext(ctx, network, addr)
	}, func(ips []net.IPAddr) (net.Conn, error) {
		return d.dialEach(ctx, network, ips, port)
	})
	var op *net.OpError
	if err != nil && !errors.As(err, &op) { // a lookup's error, in what net.Dialer wraps it in
		err = &net.OpError{Op: "dial", Net: network, Err: err}
	}
	return conn, err
}

// DialTLS connects to addr and does the TLS handshake, as tls.Dialer does.
func DialTLS(ctx context.Context, network, addr string, cfg *tls.Config) (net.Conn, error) {
	return Dialer{}.DialTLS(ctx, network, addr, cfg)
}

// DialTLS is DialTLS with d's connection; d.Timeout doesn't count the handshake.
func (d Dialer) DialTLS(ctx context.Context, network, addr string, cfg *tls.Config) (net.Conn, error) {
	raw, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	if cfg.ServerName == "" {
		cfg = cfg.Clone()
		cfg.ServerName, _, _ = net.SplitHostPort(addr)
	}
	conn := tls.Client(raw, cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

// LookupIPAddr is host's addresses, as net.Resolver's does.
func LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	if demo := demomode.Active(); demo != nil {
		if !demo.AllowsHost(host) {
			return nil, demomode.ErrOutside
		}
		return []net.IPAddr{{IP: net.ParseIP(host).To4()}}, nil
	}
	host = inetAton(host)
	byGo := func(ctx context.Context) ([]net.IPAddr, error) { return net.DefaultResolver.LookupIPAddr(ctx, host) }
	if !mayNeedSystem(host) {
		return byGo(ctx)
	}
	return either(ctx, host, byGo, func(ips []net.IPAddr) ([]net.IPAddr, error) { return ips, nil })
}

// ResolveUDP4 is where to send UDP to addr ("host:port") over IPv4, as net.ResolveUDPAddr's
// "udp4" is.
func ResolveUDP4(ctx context.Context, addr string) (*net.UDPAddr, error) {
	if demomode.Active() != nil {
		return nil, demomode.ErrOutside
	}
	addr = numeric(addr)
	host, port, err := net.SplitHostPort(addr)
	if err != nil || isAddress(host) {
		return net.ResolveUDPAddr("udp4", addr)
	}
	byGo := func(ctx context.Context) (*net.UDPAddr, error) { // (net.ResolveUDPAddr would look the name up without ctx)
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		if err != nil {
			return nil, err
		}
		return net.ResolveUDPAddr("udp4", net.JoinHostPort(ips[0].Unmap().String(), port))
	}
	if !mayNeedSystem(host) {
		return byGo(ctx)
	}
	return either(ctx, host, byGo, func(ips []net.IPAddr) (*net.UDPAddr, error) {
		for _, ip := range ips {
			if ip.IP.To4() != nil {
				return net.ResolveUDPAddr("udp4", net.JoinHostPort(ip.String(), port))
			}
		}
		return nil, notFound(host)
	})
}

// mayNeedSystem is whether host could be a name Go can't resolve in this build.
func mayNeedSystem(host string) bool { return asksGetent && !isAddress(host) }

// isAddress is whether host needs no lookup: an IP address, or none (this computer).
func isAddress(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil || host == ""
}

// Literal is the address that host is written as, if it is one: in any way the C library reads.
func Literal(host string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(inetAton(host))
	return ip, err == nil
}

// ASCII is a host's name as DNS has it, in punycode when it's written in other letters
// (bücher.example is xn--bcher-kva.example). Letters that only look like ASCII become that
// (１27.0.0.1 is 127.0.0.1). false when it can't be one. The standard library keeps this to
// itself, but for net/http, which has a dialer told the result: one that connects to nothing.
func ASCII(host string) (string, bool) {
	plain := func(s string) bool { return !strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf }) }
	if plain(host) {
		return host, true
	}
	told := make(chan string, 1)
	t := &http.Transport{DisableKeepAlives: true, DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
		name, _, _ := net.SplitHostPort(addr)
		told <- name
		return nil, errors.New("only its name was asked for")
	}}
	t.RoundTrip(&http.Request{Method: http.MethodGet, URL: &url.URL{Scheme: "http", Host: host}, Header: http.Header{}})
	select {
	case name := <-told:
		return name, name != "" && plain(name)
	default:
		return host, false
	}
}

// numeric is addr ("host:port") with host as inetAton has it.
func numeric(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip := inetAton(host); ip != host {
		return net.JoinHostPort(ip, port)
	}
	return addr
}

// inetAton is host in the usual form when it's an IPv4 address only the C library reads as
// one, and host itself otherwise: one to four numbers, each decimal, octal (010) or
// hexadecimal (0x7f), the last filling all the bytes the others leave.
func inetAton(host string) string {
	parts := strings.Split(host, ".")
	if len(parts) > 4 || isAddress(host) {
		return host
	}
	var ip uint64
	for i, part := range parts {
		digits, base := part, 10
		if lower := strings.ToLower(part); strings.HasPrefix(lower, "0x") {
			digits, base = part[2:], 16
		} else if len(part) > 1 && part[0] == '0' {
			base = 8
		}
		n, err := strconv.ParseUint(digits, base, 32)
		room := 8 // bits
		if i == len(parts)-1 {
			room = 8 * (5 - len(parts))
		}
		if err != nil || n>>room != 0 {
			return host
		}
		ip = ip<<room | n
	}
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}).String()
}

// either is byGo's result, or bySystem's with the addresses getent has for host when Go
// can't resolve it. A name DNS has no business with (systemFirst) goes to getent first: a
// DNS server that drops the question would use up all the time there is. With neither
// finding it, the error is Go's, a *net.DNSError; but getent's own "no" for a name asked
// there first, as Python said it.
func either[T any](ctx context.Context, host string, byGo func(context.Context) (T, error), bySystem func([]net.IPAddr) (T, error)) (T, error) {
	var none T
	first := systemFirst(host)
	var sysErr error
	if first {
		ips, err := getent(ctx, host)
		if err == nil {
			return bySystem(ips)
		}
		if ctx.Err() != nil {
			return none, err
		}
		sysErr = err
	}
	v, err := unlessSlow(ctx, host, byGo, !first)
	var dns *net.DNSError
	if err == nil || !errors.As(err, &dns) {
		return v, err
	}
	if first {
		if errors.As(sysErr, &dns) && dns.IsNotFound {
			return none, sysErr
		}
		return none, err
	}
	ips, sysErr := getent(ctx, host)
	if sysErr == nil {
		return bySystem(ips)
	}
	if ctx.Err() != nil { // out of time, not a name that doesn't exist
		return none, sysErr
	}
	return none, err
}

// goLookupTime is how long Go's own lookup has before getent is asked instead, which knows
// this computer's name, say, without the DNS server that isn't answering (a var for tests).
var goLookupTime = time.Second

// unlessSlow is byGo's result; but when its lookup (not the connection after it) has taken
// goLookupTime, or half the time there is if that's less, a *net.DNSError. A lookup with
// nothing to ask after it (no getent here, or cut is false: it has been asked) has all the
// time there is.
func unlessSlow[T any](ctx context.Context, host string, byGo func(context.Context) (T, error), cut bool) (T, error) {
	if _, err := exec.LookPath("getent"); err != nil || !cut {
		return byGo(ctx)
	}
	wait := goLookupTime
	if end, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(end)/2)
	}
	goCtx, stop := context.WithCancel(ctx)
	defer stop()
	slow := time.AfterFunc(wait, stop)
	defer slow.Stop()
	v, err := byGo(httptrace.WithClientTrace(goCtx, &httptrace.ClientTrace{ // (net's own lookups tell it too)
		DNSDone: func(httptrace.DNSDoneInfo) { slow.Stop() },
	}))
	if err != nil && goCtx.Err() != nil && ctx.Err() == nil {
		return v, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true, IsTemporary: true}
	}
	return v, err
}

// systemFirst is whether host isn't DNS's to answer: a .local name (mDNS's, RFC 6762; Go
// with cgo leaves those to the C library too).
func systemFirst(host string) bool {
	host = strings.TrimSuffix(host, ".")
	return len(host) > len(".local") && strings.EqualFold(host[len(host)-len(".local"):], ".local")
}

// errNoAnswer is getent failing without saying the name doesn't exist: it isn't installed,
// or no server answered.
var errNoAnswer = errors.New("getent: no answer")

// firstPart keeps the first 64 KiB written to it, and drops the rest: many more addresses
// than any device has.
type firstPart []byte

func (f *firstPart) Write(p []byte) (int, error) {
	*f = append(*f, p[:min(len(p), 64<<10-len(*f))]...)
	return len(p), nil
}

// getent is host's addresses from the C library, in its order: a *net.DNSError when it has
// none or ctx ended first.
func getent(ctx context.Context, host string) ([]net.IPAddr, error) {
	if ctx.Err() != nil {
		return nil, ended(ctx, host)
	}
	cmd := exec.CommandContext(ctx, "getent", "ahosts", "--", host)
	cmd.WaitDelay = 100 * time.Millisecond // if something of getent's outlives it
	var out firstPart
	cmd.Stdout = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ended(ctx, host)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 2 { // "could not be found"
			return nil, notFound(host)
		}
		return nil, errNoAnswer
	}
	var ips []net.IPAddr
	seen := map[netip.Addr]bool{}
	for _, line := range strings.Split(string(out), "\n") { // one for each address and socket type
		word, _, whole := strings.Cut(line, " ")
		a, err := netip.ParseAddr(word)
		if err != nil || !whole || seen[a] {
			continue
		}
		seen[a] = true
		ips = append(ips, net.IPAddr{IP: a.AsSlice(), Zone: a.Zone()})
	}
	if len(ips) == 0 {
		return nil, errNoAnswer
	}
	return ips, nil
}

// notFound is the error for a name that doesn't exist, as Go's resolver gives it.
func notFound(host string) error {
	return &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// ended is the error for a lookup ctx ended, as Go's resolver gives it.
func ended(ctx context.Context, host string) error {
	err := ctx.Err()
	text := "operation was canceled"
	if errors.Is(err, context.DeadlineExceeded) {
		text = "i/o timeout"
	}
	return &net.DNSError{UnwrapErr: err, Err: text, Name: host, IsTimeout: errors.Is(err, context.DeadlineExceeded)}
}

// dialEach connects to the first of ips that answers, in order: each has its share of the
// time left, so one that never answers leaves some for the next. The error is the last
// one's, as Python's create_connection gives it.
func (d Dialer) dialEach(ctx context.Context, network string, ips []net.IPAddr, port string) (net.Conn, error) {
	var conn net.Conn
	var err error
	for i, ip := range ips { // getent gives one at least
		plain := net.Dialer{LocalAddr: d.LocalAddr, ControlContext: d.ControlContext}
		if end, ok := ctx.Deadline(); ok {
			plain.Timeout = time.Until(end) / time.Duration(len(ips)-i)
		}
		if conn, err = plain.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
			return conn, nil
		}
	}
	return nil, err
}
