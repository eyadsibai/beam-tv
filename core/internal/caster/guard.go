package caster

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// A link's server chooses what the relay fetches next: a redirect, a playlist's entries. This is
// what keeps it from sending Beam to this computer or the home network. What counts is the address
// a connection is really about to be made to, each time: a name's answer can change.

// Page is the link the user gave, or a library's address for its video. When it's at home (a
// library, a film on a home server), its media may be too: at that host and port only.
type Page struct {
	URL  string
	home []netip.Addr // its addresses at home; none when it's on the web
}

// visit connects to a link's host once, to see whether it's at home. That's before anything asks
// its server for something, so no answer of the server's has a part in it, and a name that only
// later becomes a home address isn't let in.
func visit(ctx context.Context, link string) *Page {
	p := &Page{URL: link}
	req, err := http.NewRequest(http.MethodGet, link, nil)
	if err != nil {
		return p
	}
	if proxy, err := http.ProxyFromEnvironment(req); proxy != nil || err != nil {
		return p // the proxy connects, and Beam never sees where to
	}
	u := req.URL
	ctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	c, err := netdial.Dialer{}.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), portOf(u)))
	if err != nil {
		return p
	}
	c.Close()
	to, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil || !atHome(to.Addr()) {
		return p
	}
	p.home = []netip.Addr{plain(to.Addr())}
	// A server at home may have several addresses there, and a later look-up give another first
	ips, _ := netdial.LookupIPAddr(ctx, u.Hostname())
	for _, ip := range ips {
		if a, ok := netip.AddrFromSlice(ip.IP); ok && atHome(a) {
			p.home = append(p.home, plain(a))
		}
	}
	return p
}

// owns says whether an address is on the page's own host.
func (p *Page) owns(to *url.URL) bool {
	if p == nil {
		return false
	}
	u, err := url.Parse(p.URL)
	return err == nil && sameHost(u, to)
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
	return eachOwn(func(own netip.Prefix) bool {
		least := 48
		if ip.Is4() {
			least = 16 // a wider one is a provider's or a tunnel's
		}
		return own.Addr() == ip || own.Bits() >= least && own.Contains(ip)
	})
}

// onThisComputer says whether a connection to an address ends here.
func onThisComputer(ip netip.Addr) bool {
	ip = plain(ip)
	return ip.IsLoopback() || ip.IsUnspecified() || eachOwn(func(own netip.Prefix) bool { return own.Addr() == ip })
}

// ownAddresses are this computer's (a var for the tests).
var ownAddresses = net.InterfaceAddrs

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

// looksAtHome is all that can be said of a host a proxy connects to. A name that isn't plain
// ASCII could be read as any other.
func looksAtHome(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, ok := netdial.Literal(host); ok {
		return atHome(ip)
	}
	_, top, dotted := cutLast(host, ".")
	return !dotted || slices.Contains([]string{"localhost", "localdomain", "local", "lan", "home", "internal"}, top) ||
		strings.HasSuffix(host, ".home.arpa") || strings.ContainsFunc(host, func(r rune) bool { return r > '~' })
}

func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return "", s, false
}

// step is one request of the relay's, as what connects for it sees it.
type step struct {
	proxy *url.URL     // the user's own, from the environment; nil for none
	home  []netip.Addr // the addresses at home it may go to
	port  int          // the relay's: never itself
	kept  atomic.Pointer[netip.Addr]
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
	ip := plain(to.Addr())
	if err == nil && (!atHome(ip) || slices.Contains(s.home, ip)) && !(int(to.Port()) == s.port && onThisComputer(ip)) {
		return nil
	}
	s.kept.Store(&ip)
	return errKept
}

// madeUp are the addresses that some VPN and proxy apps answer every name with ("fake IP"). What a
// connection there reaches is the app's to say, and it may well be at home: so they're refused, as
// no one can tell.
var madeUp = netip.MustParsePrefix("198.18.0.0/15")

func errLeadsTo(ip netip.Addr) *Error {
	if madeUp.Contains(ip) {
		return &Error{"the link's video leads to " + ip.String() + ". VPN and proxy apps make up such addresses for every site, those at home too, " +
			"so Beam can't tell where it goes; turn off the app's fake IP setting, and try again", "the link's video leads to an address that a VPN or proxy app made up"}
	}
	return errLeadsHome(ip.String())
}

// Why a link's media wasn't fetched. The user is told where it led; the log isn't.
func errLeadsHome(where string) *Error {
	return &Error{"the link's video leads to " + where + ", on this computer or the home network. Beam goes there only for a link " +
		"that is at that address itself; if it's your own server, give its link", "the link's video leads to this computer or the home network"}
}

var (
	errDASH = &Error{"the link's video is a DASH manifest, which Beam can't play; try another link to the same video, or the TV's own app",
		"the link's video is a DASH manifest"}
	errPlaylist = &Error{"the link's playlist has an address in it that isn't a web address, so Beam doesn't play it",
		"the link's playlist has an address in it that isn't a web address"}
	errAround = &Error{"the link's video has addresses in it that Beam can't check, so it wasn't fetched from them",
		"ffmpeg was kept from fetching an address by itself"}
)

// notForFFmpeg is an entry of a playlist that isn't a web address, or only looks like one, and
// that ffmpeg might follow by itself. A key's own kind (data:, skd:, urn:) isn't one of them.
var notForFFmpeg = regexp.MustCompile(`(?i)^(https?:(/?[^/]|/?$)|(httpproxy|tcp|tls|udp|udplite|rtp|rtsp|rtmp[a-z]*|ftp|sftp|gopher|file|fd|pipe|unix|` +
	`concat|concatf|subfile|cache|async|crypto|hls|mmsh|mmst)[+:,])`)

// startMax is how far into a body a DASH manifest is looked for: far more than any honest one has
// before its first element.
const startMax = 64 << 10

// sniff says whether a body is a DASH manifest, and gives the whole of it back.
func sniff(body io.Reader) (dash bool, whole io.Reader) {
	var read bytes.Buffer
	dash = startsDASH(bufio.NewReader(io.TeeReader(io.LimitReader(body, startMax), &read)), true)
	return dash, io.MultiReader(&read, body)
}

// startsDASH looks for what ffmpeg knows a manifest by, <MPD in any case, in a body that starts as
// XML does. What may come before that: a byte order mark, white space, the ID3 tags that ffmpeg
// skips, and gzip that nobody asked for. It reads no further than it has to: a live video has no end.
func startsDASH(r *bufio.Reader, packed bool) bool {
	for {
		c, err := r.ReadByte()
		switch {
		case err != nil:
			return false
		case strings.IndexByte("\xef\xbb\xbf \t\r\n\v\f", c) >= 0:
		case c == 'I':
			tag, _ := r.Peek(9) // "D3", the version, the flags, and the size in four 7-bit parts
			if len(tag) < 9 || string(tag[:2]) != "D3" {
				return false
			}
			size := int(tag[5]&0x7f)<<21 | int(tag[6]&0x7f)<<14 | int(tag[7]&0x7f)<<7 | int(tag[8]&0x7f)
			if tag[4]&0x10 != 0 { // it has a footer
				size += 10
			}
			if _, err := r.Discard(len(tag) + size); err != nil {
				return false
			}
		case c == 0x1f && packed:
			r.UnreadByte()
			unpacked, err := gzip.NewReader(r)
			return err == nil && startsDASH(bufio.NewReader(io.LimitReader(unpacked, startMax)), false)
		case c == '<':
			return findsMPD(r)
		default:
			return false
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
