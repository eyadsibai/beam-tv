package caster

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
	"github.com/eyadsibai/beam-tv/core/internal/shared/urlopen"
)

// A link's server chooses what the relay fetches next: a redirect, a playlist's entries. This is
// what keeps it from sending Beam to this computer or the home network. What counts is the address
// a connection is really about to be made to, each time: a name's answer can change.

// Page is the link the user gave, or a library's address for its video. When it's at home (a
// library, a film on a home server), its media may be too: at that address and port only.
type Page struct {
	URL    string
	home   netip.Addr // its address at home; none (not valid) when it's on the web
	missed bool       // it didn't answer, so there's no telling
	public bool       // it was at home, but by a name that anyone could have (visit)
	theirs bool       // the user gave Beam this address (theUsersOwn): a library's
}

// visitDial is how visit connects (a var for the tests, which see that none reaches the network).
var visitDial = netdial.Dialer{}.DialContext

// proxyOf is the user's proxy for a request, from the environment (a var for the tests, which
// aren't the developer's to proxy).
var proxyOf = http.ProxyFromEnvironment

// visit connects to a link's host once, to see whether it's at home. That's before anything asks
// its server for something, so no answer of the server's has a part in it, and a name that only
// later becomes a home address isn't let in. Nor is a name that anyone could have: its owner says
// where it leads, and may say a home address. It's at home only as an address, a name that only a
// home network has (nas.local, nas), one the user gave Beam (theUsersOwn), or, over HTTPS, a
// name whose certificate the server there shows: whoever points a name at a home address can't
// have a device there show one.
func visit(ctx context.Context, link string) *Page {
	p := &Page{URL: link, theirs: ctx.Value(usersOwn{}) != nil}
	req, err := http.NewRequest(http.MethodGet, link, nil)
	if err != nil {
		return p
	}
	if proxy, err := proxyOf(req); proxy != nil || err != nil {
		return p // the proxy connects, and Beam never sees where to
	}
	u := req.URL
	if u.Hostname() == "" {
		return p
	}
	ctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	c, err := visitDial(ctx, "tcp", net.JoinHostPort(u.Hostname(), portOf(u)))
	if err != nil {
		p.missed = true
		return p
	}
	defer c.Close()
	to, err := netip.ParseAddrPort(c.RemoteAddr().String())
	switch {
	case err != nil || !atHome(to.Addr()):
	case looksAtHome(u.Hostname()) || p.theirs || u.Scheme == "https" && showsCertificate(ctx, c, u.Hostname()):
		// this one alone: the rest of what a name is answered with may be anybody's. Its zone
		// stays: the same number on another network may be another device
		p.home = to.Addr().Unmap()
	default:
		p.public = true
	}
	return p
}

type usersOwn struct{}

// theUsersOwn is for a visit to an address that the user gave Beam (a library's): its name is
// theirs, so it's at home if their DNS says so.
func theUsersOwn(ctx context.Context) context.Context {
	return context.WithValue(ctx, usersOwn{}, true)
}

// visitRoots are the certificate authorities a server at home is checked by (the system's when
// nil; a var for the tests).
var visitRoots *x509.CertPool

// showsCertificate says whether the server at the other end of c has a valid certificate for name.
func showsCertificate(ctx context.Context, c net.Conn, name string) bool {
	name, ok := netdial.ASCII(name)
	if !ok {
		return false
	}
	t := tls.Client(c, &tls.Config{ServerName: strings.TrimRight(name, "."), RootCAs: visitRoots, MinVersion: tls.VersionTLS12})
	return t.HandshakeContext(ctx) == nil
}

// lookupIP asks the DNS, as every look-up does (netdial; a var for the tests). A name that
// doesn't exist is a *net.DNSError that says so (IsNotFound).
var lookupIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
	found, err := netdial.LookupIPAddr(ctx, host)
	ips := make([]netip.Addr, 0, len(found))
	for _, a := range found {
		if ip, ok := netip.AddrFromSlice(a.IP); ok {
			ips = append(ips, ip.WithZone(a.Zone))
		}
	}
	return ips, err
}

// lookupWait is how long a look-up has
const lookupWait = 5 * time.Second

// lookedUp is what this computer's DNS answers for a name a proxy is asked for.
type lookedUp struct {
	home   netip.AddrPort // an answer at home, where the proxy may well connect
	pin    netip.AddrPort // else the address the proxy is to connect to, the first answer
	madeUp bool           // there's none, as every answer is one a VPN or proxy app made up
}

// leadsHome says whether a name a proxy is asked for has an address at home: all the answers
// count, as the proxy may take any. Otherwise it's the address the proxy is to connect to: the
// proxy isn't given the name to look up again, as its answer may have changed by then (DNS
// rebinding, #358). There's none to give for a name the DNS says there's no such name for, or an
// address that a VPN or proxy app made up: the proxy alone knows where those go. When the DNS
// fails to answer, there's no telling: err.
func leadsHome(ctx context.Context, name string, port int) (lookedUp, error) {
	ctx, stop := context.WithTimeout(ctx, lookupWait)
	defer stop()
	ips, err := lookupIP(ctx, strings.ToLower(strings.TrimRight(name, ".")))
	if dnsErr := (*net.DNSError)(nil); errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return lookedUp{}, nil
	} else if err != nil {
		return lookedUp{}, err
	}
	for _, ip := range ips {
		if ip = plain(ip); atHome(ip) && !isMadeUp(ip) {
			return lookedUp{home: netip.AddrPortFrom(ip, uint16(port))}, nil
		}
	}
	for _, ip := range ips {
		if ip = plain(ip); !isMadeUp(ip) && !ip.IsUnspecified() {
			return lookedUp{pin: netip.AddrPortFrom(ip, uint16(port))}, nil
		}
	}
	return lookedUp{madeUp: len(ips) > 0}, nil
}

// proxyLooksUp is whether the user says that their proxy looks names up itself, and knows names
// this computer's DNS has no answer for, or fails to look up (CAST_PROXY_DNS=1: a company's
// proxy, split DNS, a proxy app that answers made-up addresses, a network where only the proxy
// resolves names). Then such a name goes to the proxy, which looks it up
// itself, as before #358. A name this computer's DNS answers is still given as its address.
func proxyLooksUp() bool {
	v, _ := config.Setting("CAST_PROXY_DNS", "")
	return v == "1"
}

// errProxyOnly is a name that the proxy alone could find an address for.
func errProxyOnly(host string, madeUp bool) *Error {
	why := "Rimokon found no address of its own for " + host + ", so it can't tell where the proxy would take it. "
	if madeUp {
		why = "Rimokon got a made-up address for " + host + ": your proxy app answers made-up addresses, and finds the real one itself, so Rimokon can't tell where it would take it. "
	}
	return &Error{why + "If your proxy looks names up itself (a proxy app, a company's proxy, or split DNS), set proxy_dns = true in [cast] in Rimokon's config.toml, then run: cast quit",
		"a proxied cast's name has no address but the proxy's"}
}

// usersOwn says whether the user gave Beam the page's address.
func (p *Page) usersOwn() bool { return p != nil && p.theirs }

// owns says whether an address is on the page's own host, by its name as it was given or as
// the proxy is asked for it (bücher.example, xn--bcher-kva.example): a playlist's own entries
// have the second.
func (p *Page) owns(to *url.URL) bool {
	if p == nil {
		return false
	}
	u, err := url.Parse(p.URL)
	return err == nil && u.Hostname() != "" && asASCII(u.Hostname()) == asASCII(to.Hostname()) && samePort(u, to)
}

// asASCII is a name as it's looked up, or as it is when it can't be, in small letters.
func asASCII(name string) string {
	if ascii, ok := netdial.ASCII(name); ok {
		name = ascii
	}
	return asciiLower(name)
}

// mayBe says whether an address may be the page's own server at home by another name, or by its
// number (its settings may have either): it's one if that's where the connection goes (guard).
func (p *Page) mayBe(to *url.URL) bool {
	if p == nil || !p.home.IsValid() || to.Hostname() == "" {
		return false
	}
	u, err := url.Parse(p.URL)
	return err == nil && samePort(u, to)
}

func plain(ip netip.Addr) netip.Addr { return ip.WithZone("").Unmap() }

func prefixes(list ...string) (out []netip.Prefix) {
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

var (
	notWebV4 = prefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/3")
	webV6 = netip.MustParsePrefix("2000::/3") // the rest is this computer's, a network's own, or nobody's
	nat64 = netip.MustParsePrefix("64:ff9b::/96")
	// Protocols' own, Teredo's among them: it has an IPv4 address inside, scrambled
	special = netip.MustParsePrefix("2001::/23")
	sixTo4  = netip.MustParsePrefix("2002::/16")
)

// atHome is homeAddress, but for the tests: they have this computer's addresses alone.
var atHome = homeAddress

// homeAddress says whether an address is on this computer or its network, or none that's on the web.
func homeAddress(ip netip.Addr) bool {
	ip = plain(ip)
	if ip.Is4() {
		return slices.ContainsFunc(notWebV4, func(p netip.Prefix) bool { return p.Contains(ip) }) || onOurNetwork(ip)
	}
	b := ip.As16()
	switch {
	case nat64.Contains(ip): // an IPv4 address, as a network without IPv4 writes it
		return homeAddress(netip.AddrFrom4([4]byte(b[12:])))
	case !webV6.Contains(ip), special.Contains(ip):
		return true
	case sixTo4.Contains(ip) && homeAddress(netip.AddrFrom4([4]byte(b[2:6]))):
		return true
	}
	return onOurNetwork(ip)
}

// onOurNetwork is for addresses that anyone could have: this computer's own, and its neighbours',
// as a home's devices have public IPv6 addresses.
func onOurNetwork(ip netip.Addr) bool {
	least := 48
	if ip.Is4() {
		least = 16 // a wider one is a provider's or a tunnel's
	}
	near := func(n netip.Prefix) bool { return n.Bits() >= least && n.Contains(ip) }
	return eachOwn(func(own netip.Prefix) bool { return own.Addr() == ip || near(own) }) ||
		ip.Is6() && slices.ContainsFunc(linkRoutes(), near)
}

// onThisComputer says whether a connection to an address ends here.
func onThisComputer(ip netip.Addr) bool {
	ip = plain(ip)
	return ip.IsLoopback() || ip.IsUnspecified() || eachOwn(func(own netip.Prefix) bool { return own.Addr() == ip })
}

// ownAddresses are this computer's (a var for the tests).
var ownAddresses = net.InterfaceAddrs

// linkRoutes are the IPv6 networks this computer reaches without a router (a var for the tests).
// An address given by DHCPv6 is a /128, and the network it's on only a route: its neighbours are
// told by that. Linux's alone; elsewhere there's no file, and an interface's prefix is all.
var linkRoutes = func() []netip.Prefix {
	table, err := os.ReadFile("/proc/net/ipv6_route")
	if err != nil {
		return nil
	}
	return parseRoutes(string(table))
}

// parseRoutes reads /proc/net/ipv6_route: a network, its prefix's length, a source and its, the
// router, the metric, two counts, the flags, and the interface. What a router is needed for, a
// network that's refused, this computer's own addresses, and the loopback's aren't neighbours.
func parseRoutes(table string) (out []netip.Prefix) {
	const viaRouter, refused, own = 0x2, 0x200, 0x80000000
	for line := range strings.Lines(table) {
		f := strings.Fields(line)
		if len(f) != 10 || f[9] == "lo" {
			continue
		}
		dst, err1 := hex.DecodeString(f[0])
		bits, err2 := strconv.ParseUint(f[1], 16, 8)
		flags, err3 := strconv.ParseUint(f[8], 16, 32)
		if err1 != nil || err2 != nil || err3 != nil || len(dst) != 16 || flags&(viaRouter|refused|own) != 0 {
			continue
		}
		if p, err := netip.AddrFrom16([16]byte(dst)).Prefix(int(bits)); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// eachOwn asks about each of this computer's addresses, until one is. They can't be told: any may be.
func eachOwn(is func(netip.Prefix) bool) bool {
	addrs, err := ownAddresses()
	return err != nil || slices.ContainsFunc(addrs, func(a net.Addr) bool {
		n, ok := a.(*net.IPNet)
		if !ok {
			return false
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		ones, size := n.Mask.Size()
		if ip = ip.Unmap(); ip.Is4() && size == 128 {
			ones -= 96
		}
		return ok && is(netip.PrefixFrom(ip, ones))
	})
}

// looksAtHome is all that can be said of a host a proxy connects to.
func looksAtHome(host string) bool {
	host, ok := netdial.ASCII(host)
	if !ok {
		return true
	}
	host = strings.ToLower(strings.TrimRight(host, "."))
	if ip, ok := netdial.Literal(host); ok {
		return atHome(ip)
	}
	_, top, dotted := cutLast(host, ".")
	return !dotted || slices.Contains([]string{"localhost", "localdomain", "local", "lan", "home", "internal"}, top) ||
		strings.HasSuffix(host, ".home.arpa")
}

func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return "", s, false
}

// step is one request of the relay's, as what connects for it sees it.
type step struct {
	proxy  *url.URL   // the user's own, from the environment; nil for none
	home   netip.Addr // the address at home it may go to
	port   int        // the relay's: never itself
	toWeb  atomic.Bool
	kept   atomic.Pointer[netip.AddrPort]
	opened urlopen.Conns
}

type stepKey struct{}

var errKept = errors.New("not an address for a link's media")

// guard is asked before each connection of the relay's. Without a step in ctx there's none.
func guard(ctx context.Context, _, address string, _ syscall.RawConn) error {
	s, _ := ctx.Value(stepKey{}).(*step)
	if s == nil {
		return errKept
	}
	if s.proxy != nil {
		return nil // it's the proxy's address, which may well be local
	}
	to, err := netip.ParseAddrPort(address)
	if err != nil {
		return errKept
	}
	ip := plain(to.Addr())                // what kind of address it is
	itself := to.Addr().Unmap() == s.home // the home server, on its own network (its zone too)
	if (!atHome(ip) || itself) && !(int(to.Port()) == s.port && onThisComputer(ip)) {
		if !itself {
			s.toWeb.Store(true)
		}
		return nil
	}
	// The first is the one told of; but one that an app made up explains the others. A dial's
	// IPv4 and IPv6 attempts may be here at once
	to = netip.AddrPortFrom(ip, to.Port())
	for {
		was := s.kept.Load()
		if was != nil && !(isMadeUp(ip) && !isMadeUp(was.Addr())) || s.kept.CompareAndSwap(was, &to) {
			return errKept
		}
	}
}

// madeUp are the addresses that some VPN and proxy apps answer every name with ("fake IP"). What a
// connection there reaches is the app's to say, and it may well be at home: so they're refused, as
// no one can tell.
var madeUp = prefixes("198.18.0.0/15", "fc00::/18")

func isMadeUp(ip netip.Addr) bool {
	return slices.ContainsFunc(madeUp, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// whyKept is the reason that a connection for this address, to that one, wasn't made.
func (p *Page) whyKept(asked *url.URL, to netip.AddrPort) *Error {
	ip := to.Addr()
	_, literal := netdial.Literal(asked.Hostname())
	switch {
	case ip.IsUnspecified() && !literal:
		return &Error{"the name of the server that has the link's video leads nowhere (" + ip.String() + "): a DNS blocker, Pi-hole say, may be blocking it",
			"a DNS blocker may be blocking the link's video"}
	case isMadeUp(ip):
		return &Error{"the link's video leads to " + ip.String() + ". VPN and proxy apps make up such addresses for every site, those at home too, " +
			"so Rimokon can't tell where it goes. Turn off the app's fake IP setting, or set the app as http_proxy and https_proxy, then run: cast quit",
			"the link's video leads to an address that a VPN or proxy app made up"}
	case p != nil && p.missed && p.owns(asked):
		return &Error{"the link's server, " + ip.String() + ", didn't answer when Rimokon first tried it, so Rimokon couldn't tell that it's the link's own; try again",
			"the link's server didn't answer at first"}
	case p != nil && p.public && p.owns(asked):
		said := "the link's server, " + asked.Hostname() + ", is at " + ip.String() + " on the home network, but by a name that anyone could have, " +
			"which its owner may point anywhere"
		if u, err := url.Parse(p.URL); err == nil && u.Scheme == "https" {
			said += ", and Rimokon couldn't verify its certificate for that name. If it's your own server, add it as a media library with rimokon library add"
		} else {
			said += ". If it's your own server, give its link with its address in numbers or its .local name, or its https:// link if it has a certificate for that name"
		}
		return &Error{said, "the link's server is at home by a name that anyone could have"}
	case p != nil && plain(p.home) == ip: // (for the words: guard told the zones apart)
		if u, err := url.Parse(p.URL); err == nil && portOf(u) != strconv.Itoa(int(to.Port())) {
			return &Error{"the link's video leads to port " + strconv.Itoa(int(to.Port())) + " of " + ip.String() + ". For a link to a server at home " +
				"Rimokon goes to that server and the link's own port only, here " + portOf(u), "the link's video leads to another port at home"}
		}
	}
	return errLeadsHome(ip.String())
}

// errProxyDNS is a failed local lookup for a host the proxy would resolve again.
func errProxyDNS(host string) *Error {
	return &Error{"the DNS lookup for " + host + " failed, so Rimokon can't tell where the proxy would take it. " +
		"Check your local DNS. If your proxy looks names up itself (a proxy app, a company's proxy, or split DNS), " +
		"set proxy_dns = true in [cast] in Rimokon's config.toml, then run: cast quit. If the host is reachable directly, you can add it to NO_PROXY",
		"a DNS lookup failed while checking a proxied cast"}
}

// Why a link's media wasn't fetched. The user is told where it led; the log isn't.
func errLeadsHome(where string) *Error {
	return &Error{"the link's video leads to " + where + ", on this computer or the home network. Rimokon goes there only for a link " +
		"that is at that address itself; if it's your own server, give its link", "the link's video leads to this computer or the home network"}
}

var (
	errDASH = &Error{"the link's video is a DASH manifest, which Rimokon can't play; try another link to the same video, or the TV's own app",
		"the link's video is a DASH manifest"}
	errNoHost   = &Error{"the link's video is at an address with no server's name in it", "the link's video is at an address with no server's name in it"}
	errPlaylist = &Error{"the link's playlist has an address in it that isn't a web address, so Rimokon doesn't play it",
		"the link's playlist has an address in it that isn't a web address"}
	errAround = &Error{"the link's video has addresses in it that Rimokon can't check, so it wasn't fetched from them",
		"ffmpeg was kept from fetching an address by itself"}
)

// notForFFmpeg is an entry of a playlist that isn't a web address, or only looks like one, and
// that ffmpeg might follow by itself. A key's own kind (data:, skd:, urn:) isn't one of them.
var notForFFmpeg = regexp.MustCompile(`(?i)^(https?:(/?[^/]|/?$)|(httpproxy|tcp|tls|udp|udplite|rtp|rtsp|rtmp[a-z]*|ftp|sftp|gopher|file|fd|pipe|unix|` +
	`concat|concatf|subfile|cache|async|crypto|hls|mmsh|mmst)[+:,])`)

// startMax is how far into a body a DASH manifest is looked for: far more than any honest one has
// before its first element.
const startMax = 64 << 10

// kind is what a body is, by its start.
type kind int

const (
	aFile     kind = iota // media, or anything
	aPlaylist             // HLS
	aManifest             // DASH
)

// sniff says what a body is, and gives the whole of it back.
func sniff(body io.Reader) (is kind, whole io.Reader) {
	var read bytes.Buffer
	is = startsAs(bufio.NewReader(io.TeeReader(io.LimitReader(body, startMax), &read)), true)
	return is, io.MultiReader(&read, body)
}

// startsAs knows a playlist by its first line, as ffmpeg does. For DASH it looks for what ffmpeg
// knows a manifest by, <MPD in any case, in a body that starts as XML does. What may come before
// that: a byte order mark, white space, the ID3 tags that ffmpeg skips, and gzip that nobody asked
// for. It reads no further than it has to: a live video has no end.
func startsAs(r *bufio.Reader, whole bool) kind {
	bare := whole // nothing but white space so far
	for {
		c, err := r.ReadByte()
		switch {
		case err != nil:
			return aFile
		case c == '#' && bare:
			for _, want := range []byte("EXTM3U") {
				if c, err := r.ReadByte(); err != nil || c != want {
					return aFile
				}
			}
			return aPlaylist
		case strings.IndexByte("\xef\xbb\xbf \t\r\n\v\f", c) >= 0:
		case c == 'I':
			tag, _ := r.Peek(9) // "D3", the version, the flags, and the size in four 7-bit parts
			if len(tag) < 9 || string(tag[:2]) != "D3" {
				return aFile
			}
			bare = false
			size := int(tag[5]&0x7f)<<21 | int(tag[6]&0x7f)<<14 | int(tag[7]&0x7f)<<7 | int(tag[8]&0x7f)
			if tag[4]&0x10 != 0 { // it has a footer
				size += 10
			}
			if _, err := r.Discard(len(tag) + size); err != nil {
				return aFile
			}
		case c == 0x1f && whole:
			r.UnreadByte()
			unpacked, err := gzip.NewReader(r)
			if err != nil {
				return aFile
			}
			return startsAs(bufio.NewReader(io.LimitReader(unpacked, startMax)), false)
		case c == '<' && findsMPD(r):
			return aManifest
		default:
			return aFile
		}
	}
}

func findsMPD(r *bufio.Reader) bool {
	const name = "<mpd"
	at := 1 // the first < has been read
	for {
		c, err := r.ReadByte()
		if err != nil {
			return false
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		switch {
		case c == name[at]:
			if at++; at == len(name) {
				return true
			}
		case c == '<':
			at = 1
		default:
			at = 0
		}
	}
}
