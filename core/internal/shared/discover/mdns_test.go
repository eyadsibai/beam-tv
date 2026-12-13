package discover

import (
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"reflect"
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
	for i := range got {
		got[i].key = ""
	}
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
	tv := []Service{{Type: AndroidTVService, Port: 6466, TXT: map[string]string{"fn": "no"}}}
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

// Whatever comes, it's read without a panic, and what's kept of it is safe to print.
func FuzzServices(f *testing.F) {
	for _, a := range corpus(f) {
		f.Add(a.data(f))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, s := range parseServices(data, []string{CastService, AndroidTVService}) {
			texts := []string{s.Name}
			for _, v := range s.TXT {
				texts = append(texts, v)
			}
			for _, v := range texts {
				if strings.ContainsFunc(v, func(r rune) bool { return !unicode.IsPrint(r) }) || len([]rune(v)) > 128 {
					t.Errorf("%q", v)
				}
			}
		}
	})
}
