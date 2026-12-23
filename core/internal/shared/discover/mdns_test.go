package discover

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"
)

type corpusAnswer struct {
	What string
	Hex  string
	Cast *struct {
		ID, Name, Model string
		Video           bool
	}
}

func (a corpusAnswer) data(t testing.TB) []byte {
	b, err := hex.DecodeString(a.Hex)
	if err != nil {
		t.Fatal(a.What, err)
	}
	return b
}

// corpus are answers with what discover.py says of them, which tests/test_chromecast.py
// holds it to.
func corpus(t testing.TB) []corpusAnswer {
	data, err := os.ReadFile("testdata/cast_answers.json")
	if err != nil {
		t.Fatal(err)
	}
	var all []corpusAnswer
	if err := json.Unmarshal(data, &all); err != nil {
		t.Fatal(err)
	}
	if len(all) < 80 {
		t.Fatalf("%d answers", len(all))
	}
	return all
}

func TestCastOfIsCastInfo(t *testing.T) {
	for _, a := range corpus(t) {
		got, ok := castOf(parseServices(a.data(t), []string{CastService}))
		if ok != (a.Cast != nil) {
			t.Errorf("%s: a device: %v", a.What, ok)
		} else if ok && got != Cast(*a.Cast) {
			t.Errorf("%s: %+v, want %+v", a.What, got, *a.Cast)
		}
	}
}

func TestQuestion(t *testing.T) {
	want := "\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x0b_googlecast\x04_tcp\x05local\x00\x00\x0c\x80\x01"
	if got := string(question(CastService)); got != want {
		t.Errorf("%q", got)
	}
}

// One answer may tell of several kinds of service, and only those asked for are in it.
func TestServicesOfSeveralTypes(t *testing.T) {
	var body []byte
	add := func(owner string, kind byte, data []byte) {
		q := question(owner)
		body = append(append(body, q[12:len(q)-4]...), 0, kind, 0x80, 1, 0, 0, 0, 120, 0, byte(len(data)))
		body = append(body, data...)
	}
	name := func(s string) []byte { q := question(s); return q[12 : len(q)-4] }
	const tv, cast, play = "Den\x1b TV." + AndroidTVService, "Chromecast-1." + CastService, "Den._airplay._tcp.local"
	add("_AndroidTVRemote2._tcp.local", typePTR, name(tv))
	add(CastService, typePTR, name(cast))
	add("_airplay._tcp.local", typePTR, name(play))
	add(tv, typeSRV, []byte{0, 0, 0, 0, 0x19, 0x42, 0})
	add(tv, typeTXT, []byte("\x05bt=AA"))
	add(cast, typeTXT, []byte("\x04ca=5"))
	data := append([]byte{0, 0, 0x84, 0, 0, 0, 0, 6, 0, 0, 0, 0}, body...)
	want := []Service{
		{Type: CastService, Name: "Chromecast-1", Port: -1, TXT: map[string]string{"ca": "5"}},
		{Type: AndroidTVService, Name: "Den TV", Port: 6466, TXT: map[string]string{"bt": "AA"}},
	}
	got := parseServices(data, []string{CastService, AndroidTVService})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+q\nwant %+q", got, want)
	}
	if got := parseServices(data, []string{AndroidTVService}); len(got) != 1 || got[0].Type != AndroidTVService {
		t.Errorf("Android TVs only: %+q", got)
	}
}

func TestCastsAreByAddress(t *testing.T) {
	ip := netip.MustParseAddr
	cast := func(name, caps string) []Service {
		return []Service{{Type: CastService, Port: castPort, TXT: map[string]string{"fn": name, "ca": caps}}}
	}
	tv := []Service{{Type: AndroidTVService, Port: -1, TXT: map[string]string{"fn": "no"}}}
	got := Casts([]Answer{
		{ip("192.0.2.1"), cast("speaker", "4")}, {ip("192.0.2.1"), cast("screen", "5")}, {ip("192.0.2.1"), cast("later", "5")},
		{ip("192.0.2.2"), cast("screen", "5")}, {ip("192.0.2.2"), cast("speaker", "4")},
		{ip("192.0.2.3"), tv},
	})
	want := map[netip.Addr]Cast{ip("192.0.2.1"): {Name: "screen", Video: true}, ip("192.0.2.2"): {Name: "screen", Video: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

// message is an mDNS answer with these records in it, each whole.
func message(records ...[]byte) []byte {
	head := []byte{0, 0, 0x84, 0, 0, 0, 0, byte(len(records)), 0, 0, 0, 0}
	return append(head, bytes.Join(records, nil)...)
}

func wire(name string) []byte { q := question(name); return q[12 : len(q)-4] }

func rr(owner []byte, kind byte, data []byte) []byte {
	size := len(data)
	return slices.Concat(owner, []byte{0, kind, 0x80, 1, 0, 0, 0, 120, byte(size >> 8), byte(size)}, data)
}

// cast is an answer that tells of one Google Cast service, at a port.
func cast(name string, port int) []byte {
	own := wire(name + "." + CastService)
	return message(rr(wire(CastService), typePTR, own), rr(own, typeSRV, []byte{0, 0, 0, 0, byte(port >> 8), byte(port), 0}),
		rr(own, typeTXT, []byte("\x05fn="+name[:2]+"\x04ca=5")))
}

func TestANameIsNoLongerThanDNSAllows(t *testing.T) {
	label := func(n int) string { return strings.Repeat("a", n) }
	long := strings.Join([]string{label(63), label(63), label(63), label(61)}, ".")
	if got, end, err := dnsName(wire(long), 0); got != long || end != 255 || err != nil {
		t.Error(len(got), end, err)
	}
	if _, _, err := dnsName(wire(long+"a"), 0); err == nil {
		t.Error("256 bytes")
	}
	// One that goes round in a pointer, 11 times
	if _, _, err := dnsName(append(append([]byte{63}, label(63)...), 0xC0, 0), 0); err == nil {
		t.Error("a pointer to itself")
	}
}

func TestOnlySoManyServicesAndKeys(t *testing.T) {
	ptr := wire(AndroidTVService)
	var records [][]byte
	for i := range 40 {
		records = append(records, rr(ptr, typePTR, wire(string(rune('A'+i/10))+string(rune('0'+i%10))+"."+AndroidTVService)))
	}
	slices.Reverse(records)
	got := parseServices(message(records...), []string{AndroidTVService})
	if len(got) != maxServices || got[0].Name != "A0" || got[15].Name != "B5" {
		t.Errorf("%d: %+v", len(got), got)
	}
	var txt []byte
	for i := range 100 {
		txt = append(txt, 4, byte('A'+i/10), byte('0'+i%10), '=', 'x')
	}
	if got := parseTXT(txt); len(got) != maxKeys || got["a0"] != "x" {
		t.Error(len(got))
	}
	// A key with anything in it that isn't safe to print is nobody's
	if got := parseTXT([]byte("\x05\x1bfn=x\x04 a=x\x04FN=y")); !reflect.DeepEqual(got, map[string]string{"fn": "y"}) {
		t.Errorf("%+q", got)
	}
	if got := parseTXT(append([]byte{131}, strings.Repeat("k", 129)+"=x"...)); len(got) != 0 {
		t.Errorf("%+q", got)
	}
}

// The groups of speakers a device is in are announced from its address too, on other ports.
func TestGroupsAreNotDevices(t *testing.T) {
	if got := parseServices(cast("Group", 32187), []string{CastService}); len(got) != 0 {
		t.Errorf("%+v", got)
	}
	own := wire("zz." + CastService)
	records := [][]byte{rr(wire(CastService), typePTR, own), rr(own, typeTXT, []byte("\x05fn=TV"))}
	for i := range 30 { // before the device, by name
		group := wire("g" + string(rune('A'+i)) + "." + CastService)
		records = append(records, rr(wire(CastService), typePTR, group), rr(group, typeTXT, []byte("\x04fn=G")),
			rr(group, typeSRV, []byte{0, 0, 0, 0, 0x7D, 0xBB, 0}))
	}
	got := parseServices(message(records...), []string{CastService})
	if len(got) != 1 || got[0].TXT["fn"] != "TV" {
		t.Errorf("%+v", got)
	}
}

// What a search keeps stays small, whoever answers: here each answer is as large as they come,
// and full of what takes the most room for its size.
func TestWhatASearchKeepsIsSmall(t *testing.T) {
	label := append([]byte{63}, bytes.Repeat([]byte{0xFF}, 63)...)
	service := wire(CastService)
	records := [][]byte{rr(service, typePTR, slices.Concat(label, label, label, service))}
	first := 12 + len(service) + 10 // where that long name is, which the others end in
	var txt []byte
	for k := range maxKeys + 1 {
		txt = append(txt, 1, byte('>'+k))
	}
	for i := range maxServices + 4 {
		own := []byte{1, byte('0' + i), 0xC0 | byte(first>>8), byte(first)}
		records = append(records, rr(service, typePTR, own), rr(own, typeTXT, txt))
	}
	data := message(records...)
	if s := parseServices(data, []string{CastService}); len(s) != maxServices || len(s[0].TXT) != maxKeys {
		t.Fatalf("%d services: the answer isn't what it's meant to be", len(s))
	}
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := heap()
	kept := make([][]Service, 160) // 20 addresses' worth
	for i := range kept {
		kept[i] = parseServices(data, []string{CastService})
	}
	if used := (heap() - before) >> 10 / uint64(len(kept)); used > 96 {
		t.Errorf("%d KiB for an answer", used)
	} else {
		t.Logf("%d KiB for an answer of %d bytes", used, len(data))
	}
	runtime.KeepAlive(kept)
	if all := maxAnswers * 96 >> 10; all > 48 {
		t.Errorf("%d MiB for a search", all)
	}
}

// Whatever comes, it's read without a panic, and what's kept of it is safe to print.
func FuzzServices(f *testing.F) {
	for _, a := range corpus(f) {
		f.Add(a.data(f))
	}
	f.Add([]byte{})
	f.Add([]byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0xc0, 12}) // compression pointer to itself
	f.Add([]byte{0, 0, 0x84, 0, 0xff, 0xff, 0, 1, 0, 0, 0, 0})     // truncated question list
	f.Add([]byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 16, 0, 1, 0, 0, 0, 0, 0xff, 0xff})
	f.Add([]byte("00\x840\x00\x00000000\v0A000000000\x0000000000\x00\x00")) // retained from a fuzz run
	// 201 complete empty TXT records exercise the parser's 200-record limit.
	packet := []byte{0, 0, 0x84, 0, 0, 0, 0, 201, 0, 0, 0, 0}
	f.Add(append(packet, bytes.Repeat([]byte{0, 0, 16, 0, 1, 0, 0, 0, 0, 0, 0}, 201)...))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 9000 { // sweep.run's datagram buffer
			return
		}
		if records, err := parseDNS(data); err == nil {
			if len(records) > 200 {
				t.Fatal("too many DNS records")
			}
			for _, r := range records {
				if r.off < 12 || r.off > len(data) || len(r.data) > len(data)-r.off {
					t.Fatal("DNS record outside the packet")
				}
			}
		}
		services := parseServices(data, []string{CastService, AndroidTVService})
		if len(services) > maxServices {
			t.Fatal("too many retained services")
		}
		for _, s := range services {
			if s.Type != CastService && s.Type != AndroidTVService || s.Port < -1 || s.Port > 65535 || len(s.TXT) > maxKeys {
				t.Fatal("service outside discovery's bounds")
			}
			texts := []string{s.Name}
			for k, v := range s.TXT {
				texts = append(texts, k, v)
			}
			for _, v := range texts {
				if strings.ContainsFunc(v, func(r rune) bool { return !unicode.IsPrint(r) }) || len([]rune(v)) > 128 {
					t.Errorf("%q", v)
				}
			}
		}
	})
}
