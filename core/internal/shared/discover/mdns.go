package discover

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/maphash"
	"maps"
	"math/big"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// The kinds of service looked for by mDNS. Lower case, as names are compared.
const (
	CastService      = "_googlecast._tcp.local"
	AndroidTVService = "_androidtvremote2._tcp.local"
	SonosService     = "_sonos._tcp.local"
	HEOSService      = "_heos-audio._tcp.local"
)

const (
	castPort  = 8009 // a Cast device's own port; groups of speakers are announced on others
	castVideo = 1    // the "video out" bit of a Cast device's capabilities (ca=)

	// More than these is someone's mischief: answers from one address, services in an answer,
	// and keys of a service
	maxFrom     = 8
	maxServices = 16
	maxKeys     = 32
	maxName     = 255 // bytes of a name in a message, with each label's length (RFC 1035, 2.3.4)
)

var maxAnswers = 512 // the most a whole search keeps: 30 MB of the worst there are

// mdnsSweep asks three times, 0.3 s apart, and listens for 3.4 s in all. From an ordinary
// port, so a device answers straight back to it ("legacy unicast", RFC 6762 6.7).
var mdnsSweep = sweep{group: netip.MustParseAddrPort("224.0.0.251:5353"), ttl: 1,
	rounds: 3, every: 300 * time.Millisecond, wait: 2800 * time.Millisecond}

// Service is something a device said by mDNS that it has. What's in it is the device's own
// words, cleaned (Clean), and no more true than it is.
type Service struct {
	Type string            // CastService, say
	Name string            // the device's own name for it, without the type
	Port int               // -1 when it didn't say
	TXT  map[string]string // keys in lower case; one that Clean would change is left out
}

// device says whether s is a device's own: a group of speakers is a Google Cast service too.
func (s *Service) device() bool {
	return s.Type != CastService || len(s.TXT) > 0 && (s.Port == -1 || s.Port == castPort)
}

// Answer is one mDNS answer: from which address (never one the answer names), and the
// devices' services in it, in the order of their names.
type Answer struct {
	From     netip.Addr
	Services []Service
}

// Browse asks every device on nets (from Networks) for services of the types given. The same
// answer again, as each device is asked more than once, is dropped, and so is one with no
// device's service in it: the groups of speakers that a device is in mustn't hide it. An error means that nothing
// could be asked.
//
// unasked is how many addresses weren't asked one by one, as nets have more than a search asks
// (1024): a device there is found only if the multicast reaches it, which is worth telling the
// user. What a network's Search leaves out of its Link isn't counted.
func Browse(ctx context.Context, nets []Network, types ...string) (answers []Answer, unasked int, err error) {
	s := mdnsSweep
	for _, t := range types {
		s.packets = append(s.packets, question(t))
	}
	type said struct {
		from netip.Addr
		what uint64
	}
	var (
		seed  = maphash.MakeSeed()
		heard = map[said]bool{}
		count = map[netip.Addr]int{}
	)
	_, unasked = batches(nets)
	err = s.run(ctx, nets, func(from netip.Addr, data []byte) {
		k := said{from, maphash.Bytes(seed, data)}
		most := maxFrom
		if len(answers) >= maxAnswers/2 { // the rest is for addresses not heard yet
			most = 1
		}
		if count[from] >= most || len(answers) == maxAnswers || heard[k] {
			return
		}
		if services := parseServices(data, types); len(services) > 0 {
			heard[k] = true
			count[from]++
			answers = append(answers, Answer{from, services})
		}
	})
	return answers, unasked, err
}

// Cast is what a Google Cast device says about itself.
type Cast struct {
	ID    string // as a UUID, or "" when it isn't one
	Name  string
	Model string
	Video bool // it has a screen (a speaker doesn't)
}

// Casts are the Google Cast devices in answers, by address: of several at one address, the
// first with a screen. Groups of speakers, which live on another port, aren't devices.
func Casts(answers []Answer) map[netip.Addr]Cast {
	found := map[netip.Addr]Cast{}
	for _, a := range answers {
		c, ok := castOf(a.Services)
		if was, had := found[a.From]; ok && (!had || c.Video && !was.Video) {
			found[a.From] = c
		}
	}
	return found
}

var castID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// castOf is the Cast device one answer tells of, if it does.
func castOf(services []Service) (Cast, bool) {
	var devices []Service
	for _, s := range services {
		if s.Type == CastService && s.device() {
			devices = append(devices, s)
		}
	}
	if len(devices) == 0 {
		return Cast{}, false
	}
	d := devices[max(0, slices.IndexFunc(devices, func(s Service) bool { return hasVideo(s.TXT) }))]
	c := Cast{Name: d.TXT["fn"], Model: d.TXT["md"], Video: hasVideo(d.TXT)}
	if id := py.Lower(d.TXT["id"]); castID.MatchString(id) {
		c.ID = id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
	}
	return c, true
}

func hasVideo(txt map[string]string) bool {
	caps, ok := py.Int(txt["ca"])
	return ok && new(big.Int).And(caps, big.NewInt(castVideo)).Sign() != 0
}

// Clean is text from the network made safe to print: one line, no control or escape
// characters. discover.py's _clean, as it was.
func Clean(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		was := space
		if space = py.IsSpace(r); space {
			r = ' '
		}
		if space && was || !unicode.IsPrint(r) {
			continue
		}
		b.WriteRune(r)
	}
	return py.Strip(b.String())
}

// ---------- DNS messages (RFC 1035, 4), read as discover.py did ----------

const typePTR, typeTXT, typeSRV = 12, 16, 33

var errDNS = errors.New("not a DNS answer")

// question asks for a service's PTR records, and for a direct answer (RFC 6762, 5.4).
func question(service string) []byte {
	q := []byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, label := range strings.Split(service, ".") {
		q = append(append(q, byte(len(label))), label...)
	}
	return append(q, 0, 0, typePTR, 0x80, 1)
}

// dnsName is the name at off, its labels joined by dots, and the offset after it; it follows
// a few compression pointers. They could make a long name of a short message, many times over,
// so none is longer than DNS allows.
func dnsName(data []byte, off int) (string, int, error) {
	var labels []string
	end, pointers, size := -1, 0, 1
	for range 64 {
		if off >= len(data) {
			return "", 0, errDNS
		}
		n := int(data[off])
		switch {
		case n == 0:
			if end < 0 {
				end = off + 1
			}
			return strings.Join(labels, "."), end, nil
		case n&0xC0 == 0xC0:
			if off+1 >= len(data) || pointers > 10 {
				return "", 0, errDNS
			}
			if end < 0 {
				end = off + 2
			}
			off, pointers = (n&0x3F)<<8|int(data[off+1]), pointers+1
		case n > 63 || off+1+n > len(data) || size+1+n > maxName:
			return "", 0, errDNS
		default:
			size += 1 + n
			labels = append(labels, py.DecodeReplace(data[off+1:off+1+n]))
			off += 1 + n
		}
	}
	return "", 0, errDNS
}

type record struct {
	name string // in lower case
	kind uint16
	data []byte
	off  int // where data starts in the message, for the names in it
}

// parseDNS is the answer, authority and additional records of a DNS answer (200 at most).
func parseDNS(data []byte) ([]record, error) {
	if len(data) < 12 || data[2]&0x80 == 0 {
		return nil, errDNS
	}
	count := func(i int) int { return int(binary.BigEndian.Uint16(data[i:])) }
	off := 12
	for range count(4) {
		_, next, err := dnsName(data, off)
		if err != nil {
			return nil, err
		}
		off = next + 4
	}
	var records []record
	for range min(count(6)+count(8)+count(10), 200) {
		name, next, err := dnsName(data, off)
		if err != nil || next+10 > len(data) {
			return nil, errDNS
		}
		size := count(next + 8)
		if off = next + 10; off+size > len(data) {
			return nil, errDNS
		}
		records = append(records, record{py.Lower(name), uint16(count(next)), data[off : off+size], off})
		off += size
	}
	return records, nil
}

// parseServices are the devices' services of some types that a DNS answer tells of, in the
// order of their names (the first maxServices), each with its own TXT and port: a Cast device and its speaker group can answer
// together, and mustn't lend each other theirs. None for anything malformed.
func parseServices(data []byte, types []string) []Service {
	records, err := parseDNS(data)
	if err != nil {
		return nil
	}
	found := map[string]*Service{}
	for _, r := range records {
		if r.kind != typePTR || !slices.Contains(types, r.name) {
			continue
		}
		name, _, err := dnsName(data, r.off)
		if err != nil {
			continue
		}
		if key := py.Lower(name); found[key] == nil {
			own := name
			if strings.HasSuffix(key, "."+r.name) && len(key) == len(name) {
				own = name[:len(name)-len(r.name)-1]
			}
			found[key] = &Service{Type: r.name, Name: short(Clean(own)), Port: -1}
		}
	}
	for _, r := range records {
		s := found[r.name]
		switch {
		case s == nil:
		case r.kind == typeTXT && s.TXT == nil:
			s.TXT = parseTXT(r.data)
		case r.kind == typeSRV && len(r.data) >= 6:
			s.Port = int(binary.BigEndian.Uint16(r.data[4:]))
		}
	}
	var services []Service
	for _, key := range slices.Sorted(maps.Keys(found)) {
		if s := found[key]; s.device() && len(services) < maxServices {
			services = append(services, *s)
		}
	}
	return services
}

// parseTXT are a TXT record's key=value strings, the first maxKeys: the first of each key, its
// value cleaned and kept short. A key that isn't clean and short already isn't one anybody asks for.
func parseTXT(data []byte) map[string]string {
	txt := map[string]string{}
	for len(data) > 0 && len(txt) < maxKeys {
		n := min(int(data[0]), len(data)-1)
		k, v, _ := strings.Cut(py.DecodeReplace(data[1:1+n]), "=")
		data = data[1+n:]
		if k = py.Lower(k); k == "" || k != short(Clean(k)) {
			continue
		}
		if _, had := txt[k]; !had {
			txt[k] = short(Clean(v))
		}
	}
	return txt
}

// short is s, cut to 128 characters.
func short(s string) string { return py.Head(s, 128) }
