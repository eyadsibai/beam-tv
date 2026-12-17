//go:build linux || darwin

// Package discover is beam's contract on `beam discover`, against devices on a network of
// its own (contract.Lab, Linux only). The search is beam-core's alone. Under BEAM_IMPL=go
// beam-core does the rest of the command too, and the bash beam must not run (its runs are
// noted, as its first line after its hand-over to beam-core writes them down); under
// BEAM_IMPL=python the bash beam does, with beam-core searching for it.
//
// These are the only contract tests that turn Beam's searches on (BEAM_NO_DISCOVERY empty),
// and only in a lab: loopback and dummy interfaces on TEST-NET-1, which can't reach anything.
//
// `beam setup` reads what `beam discover --json` prints, so its fields and their order are
// held word for word.
//
// It was tests/contract/test_beam_discover.py. What a lab can't show, as every address in it
// is TEST-NET-1's, is in internal/shared/discover's own tests: that only private networks are
// searched, that a network of more than 1024 addresses is narrowed to the /24 around this
// computer, that /31 and /32 networks are left out, every name in networks.go's notLANs,
// the packets' TTLs, and a public address asked for by itself (TestAt). A name given to
// beam setup is held by internal/cli's TestWanted.
package discover

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) {
	contract.Main(m, contract.Programs{"neighbour": neighbour, "stopped": stopped, "ask": ask, "alone": alone, "claims": claims})
}

const (
	renderer  = "urn:schemas-upnp-org:device:MediaRenderer:1"
	webos     = "urn:lge-com:service:webos-second-screen:1"
	samsung   = "urn:samsung.com:device:RemoteControlReceiver:1"
	heos      = "urn:schemas-denon-com:device:ACT-Denon:1"
	searching = "searching the network...\n"
	uid       = "0123456789abcdef0123456789abcdef"
	castID    = "01234567-89ab-cdef-0123-456789abcdef"
	config    = "config/beam/config"
	logFile   = "state/beam/beam.log"
	// handOverEnd is the bash beam's first line after its hand-over to beam-core: what runs
	// from there is bash's
	handOverEnd = "# ---------- the log: ~/.local/state/beam/beam.log (beam logs) ----------\n"
)

// deviceTools are what a TV or a speaker is reached with: beam discover runs none (the
// harness's own tripwires have the old TV tools).
var deviceTools = []string{"cast", "dlna", "tv-screen", "sonos", "uv", "cec-client", "adb", "avahi-resolve"}

// home is a scratch home with beam installed and a lab of its own.
type home struct {
	*contract.Home
	t   *testing.T
	lab *contract.Network
}

// The kinds of test, as to who may run a command.
const (
	goDoes   = iota // under BEAM_IMPL=go, the Go beam does every command: the bash beam never runs
	bashRuns        // the test has the bash beam run on purpose
)

// newHome is a home with nothing set up, in a lab of its own.
func newHome(t *testing.T, who int) *home {
	t.Helper()
	t.Parallel()
	return newHomeIn(t, who, contract.Lab(t))
}

func newHomeIn(t *testing.T, who int, lab *contract.Network) *home {
	t.Helper()
	h := &home{Home: contract.New(t).With("TZ=UTC", "LC_ALL=C.UTF-8"), t: t, lab: lab}
	beam := h.read("install/bin/beam")
	if strings.Count(beam, handOverEnd) != 1 {
		t.Fatalf("beam has changed: no single %q line after the hand-over to beam-core", handOverEnd)
	}
	mark := `printf "%s\n" "$*" >> '` + h.Path("bash-runs") + "'\n"
	h.File("install/bin/beam", strings.Replace(beam, handOverEnd, mark+handOverEnd, 1), 0o755)
	for _, tool := range deviceTools {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("device-runs")+`'; exit 99`)
	}
	t.Cleanup(func() {
		if ran := h.lines("device-runs"); len(ran) > 0 {
			t.Errorf("beam discover ran a device's tool: %q", ran)
		}
		if ran := h.lines("bash-runs"); contract.InGo() && who == goDoes && len(ran) > 0 {
			t.Errorf("the bash beam did %q (handed back, or never sent to beam-core)", ran)
		}
	})
	return h
}

// on is the home with Beam's searches on: only ever in its lab.
func (h *home) on(env ...string) *contract.Home {
	return h.With(append([]string{"BEAM_NO_DISCOVERY="}, env...)...)
}

// beam runs beam in the lab, the search on, with these devices on its network.
func (h *home) beam(devices []contract.Device, args ...string) *contract.LabResult {
	h.t.Helper()
	return h.lab.Beam(h.on(), devices, args...)
}

// discover is what beam discover --json finds, and what each device heard.
func (h *home) discover(devices ...contract.Device) ([]found, map[string]contract.Heard) {
	h.t.Helper()
	return h.discoverWith(h.on(), devices...)
}

func (h *home) discoverWith(in *contract.Home, devices ...contract.Device) ([]found, map[string]contract.Heard) {
	h.t.Helper()
	r := h.lab.Beam(in, devices, "discover", "--json")
	if r.Code != 0 || r.Err != searching {
		h.t.Fatalf("beam discover --json: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	return decode(h.t, r.Out), r.Heard
}

func decode(t *testing.T, text string) []found {
	t.Helper()
	var got []found
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not a list of devices: %v: %q", err, text)
	}
	return got
}

func (h *home) write(text string) {
	h.t.Helper()
	h.File(config, text, 0o600)
}

func (h *home) read(name string) string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(name))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

// lines are a file's lines, none if it isn't there.
func (h *home) lines(name string) []string {
	b, _ := os.ReadFile(h.Path(name))
	if text := strings.TrimSuffix(string(b), "\n"); text != "" {
		return strings.Split(text, "\n")
	}
	return nil
}

// found is a device as beam discover --json has it, its fields in their order.
type found struct {
	IP           string `json:"ip"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	CanCast      bool   `json:"can_cast"`
	CanControl   bool   `json:"can_control"`
	Cast         string `json:"cast"`
	SetupAs      string `json:"setup_as"`
}

// dev is a found device that can be cast to, and with these things said of it.
func dev(ip, kind, name, maker, model string, more ...func(*found)) found {
	f := found{IP: ip, Kind: kind, Name: name, Manufacturer: maker, Model: model, CanCast: true}
	for _, m := range more {
		m(&f)
	}
	return f
}

func control(f *found)                 { f.CanControl = true }
func noCast(f *found)                  { f.CanCast = false }
func castAs(id string) func(*found)    { return func(f *found) { f.Cast = id } }
func setUpAs(name string) func(*found) { return func(f *found) { f.SetupAs = name } }

// asJQ is a list as jq lays it out: two spaces a level, its text as it is.
func asJQ(t *testing.T, list []found) string {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(list); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func want(t *testing.T, got, want []found) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("found\n%s\nwant\n%s", asJQ(t, got), asJQ(t, want))
	}
}

// description is a UPnP device description; name, maker and model go in as they are. A
// renderer's services, unless it's given others.
func description(name, maker, model string) string {
	return describe(name, maker, model, "", "AVTransport", "RenderingControl")
}

func describe(name, maker, model, extra string, services ...string) string {
	var list strings.Builder
	for _, s := range services {
		fmt.Fprintf(&list, "<service><serviceType>urn:schemas-upnp-org:service:%s:1</serviceType></service>", s)
	}
	return `<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device>` +
		"<friendlyName>" + name + "</friendlyName><manufacturer>" + maker + "</manufacturer><modelName>" + model + "</modelName>" + extra +
		"<serviceList>" + list.String() + "</serviceList></device></root>"
}

// upnp is a device that answers a search for st, its description at /dd.xml.
func upnp(ip, st string, page contract.Page, more ...func(*contract.Device)) contract.Device {
	d := contract.Device{IP: ip, SSDP: []contract.SSDP{{ST: st, Location: "/dd.xml", Server: "Linux UPnP/1.0 lab/1.0"}},
		Pages: map[string]contract.Page{"/dd.xml": page}}
	for _, m := range more {
		m(&d)
	}
	return d
}

func page(body string) contract.Page { return contract.Page{Body: body} }

func server(s string) func(*contract.Device) {
	return func(d *contract.Device) { d.SSDP[0].Server = s }
}

func tcp(ports ...int) func(*contract.Device) { return func(d *contract.Device) { d.TCP = ports } }

// with is a device changed so.
func with(d contract.Device, change func(*contract.Device)) contract.Device {
	d.SSDP = slices.Clone(d.SSDP)
	change(&d)
	return d
}

func late(s float64) func(*contract.Device) {
	return func(d *contract.Device) { d.Late = time.Duration(s * float64(time.Second)) }
}

func dnsName(name string) []byte {
	var b []byte
	for p := range strings.SplitSeq(name, ".") {
		b = append(append(b, byte(len(p))), p...)
	}
	return append(b, 0)
}

// cast is a Google Cast device, as its mDNS answer says: "" for the usual.
type cast struct {
	uid, name, model, caps string
	port                   uint16
}

// answer is its answer: PTR, then its TXT and SRV.
func (c cast) answer() []byte {
	c.uid, c.name, c.model, c.caps = or(c.uid, uid), or(c.name, "Den TV"), or(c.model, "Chromecast"), or(c.caps, "4101")
	if c.port == 0 {
		c.port = 8009
	}
	service := "_googlecast._tcp.local"
	inst := dnsName(strings.ReplaceAll(c.model, " ", "-") + "-" + c.uid + "." + service)
	record := func(owner []byte, kind uint16, data []byte) []byte {
		b := binary.BigEndian.AppendUint16(slices.Clone(owner), kind)
		b = binary.BigEndian.AppendUint16(b, 1)
		b = binary.BigEndian.AppendUint32(b, 120)
		b = binary.BigEndian.AppendUint16(b, uint16(len(data)))
		return append(b, data...)
	}
	var txt []byte
	for _, s := range []string{"id=" + c.uid, "md=" + c.model, "fn=" + c.name, "ca=" + c.caps} {
		txt = append(append(txt, byte(len(s))), s...)
	}
	srv := append([]byte{0, 0, 0, 0, byte(c.port >> 8), byte(c.port)}, dnsName("cast.local")...)
	head := []byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 2}
	return slices.Concat(head, record(dnsName(service), 12, inst), record(inst, 16, txt), record(inst, 33, srv))
}

func or(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	return s
}

// castQuestion is beam's mDNS question: PTR, class IN, with the bit that asks for the answer
// to come straight back.
var castQuestion = slices.Concat([]byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0}, dnsName("_googlecast._tcp.local"), []byte{0, 12, 0x80, 1})

func castDevice(ip string, c cast) contract.Device {
	return contract.Device{IP: ip, MDNS: [][]byte{c.answer()}}
}

var (
	bravia      = upnp("192.0.2.9", renderer, page(description("Bravia", "Sony", "KD-55")))
	braviaFound = dev("192.0.2.9", "dlna", "Bravia", "Sony", "KD-55")
	chromecast  = castDevice("192.0.2.14", cast{})
	castFound   = dev("192.0.2.14", "chromecast", "Den TV", "Google", "Chromecast", castAs(castID))
)

// samsungAPI is a Samsung TV's /api/v2/ page, as Python's json.dumps writes it.
func samsungAPI(name, model string) string {
	return fmt.Sprintf(`{"device": {"name": %q, "modelName": %q}}`, name, model)
}

var house = []contract.Device{
	bravia,
	upnp("192.0.2.10", webos, page(description("[LG] webOS TV OLED83C1PVA", "LG Electronics", "OLED83C1PVA")),
		server("WebOS/4.1.0 UPnP/1.0"), tcp(3001)),
	{IP: "192.0.2.11", HTTPPort: 8001, Pages: map[string]contract.Page{"/api/v2/": page(samsungAPI("[TV] Kitchen", "QE55Q60"))}},
	{IP: "192.0.2.12", TCP: []int{6466}},
	{IP: "192.0.2.13", TCP: []int{6466}, MDNS: [][]byte{cast{uid: strings.Repeat("f", 32), name: "Attic TV", model: "BRAVIA 4K"}.answer()}},
	chromecast,
	castDevice("192.0.2.15", cast{name: "Kitchen speaker", model: "Google Home", caps: "2052"}),
	upnp("192.0.2.16", renderer, page(describe("192.0.2.16 - Sonos Arc - RINCON_1", "Sonos, Inc.", "Sonos Arc",
		"<roomName>Living Room</roomName>", "AVTransport", "RenderingControl"))),
	upnp("192.0.2.17", heos, page(description("Receiver", "Denon", "AVR-X2700H"))),
	upnp("192.0.2.18", renderer, page(describe("Study", "Yamaha Corporation", "RX-V6A",
		"<yamaha:X_device><yamaha:X_yxcControlURL>/YamahaExtendedControl/v1/</yamaha:X_yxcControlURL></yamaha:X_device>",
		"AVTransport", "RenderingControl"))),
	upnp("192.0.2.19", "upnp:rootdevice", page(describe("Router", "Acme", "R1", "", "WANIPConnection"))),
	{IP: "192.0.2.20", TCP: []int{3001}},
	castDevice("192.0.2.21", cast{uid: strings.Repeat("e", 32), name: "Downstairs", model: "Google Cast Group", port: 32187}),
	castDevice("192.0.2.22", cast{uid: "no-id", name: "Nest Hub", model: "Google Nest Hub"}),
	upnp("192.0.2.23", renderer, page(description("Tom &amp; Jerry&#39;s\n   \x1b[2JTV\x07", "Panasonic", ""))),
	upnp("192.0.2.24", samsung, page(description("The Frame", "Samsung Electronics", "QE43LS03"))),
}

var houseFound = []found{
	dev("192.0.2.10", "lg", "LG webOS TV OLED83C1PVA", "LG Electronics", "OLED83C1PVA", control, setUpAs("living")),
	dev("192.0.2.11", "samsung", "[TV] Kitchen", "Samsung", "QE55Q60", control),
	dev("192.0.2.12", "androidtv", "Android/Google TV", "", "", noCast, control),
	dev("192.0.2.13", "androidtv", "Attic TV", "", "BRAVIA 4K", control, castAs("ffffffff-ffff-ffff-ffff-ffffffffffff")),
	dev("192.0.2.20", "lg", "LG webOS TV", "LG", "", control),
	dev("192.0.2.24", "samsung", "The Frame", "Samsung Electronics", "QE43LS03", control),
	braviaFound,
	castFound,
	dev("192.0.2.22", "chromecast", "Nest Hub", "Google", "Google Nest Hub", castAs("yes")),
	dev("192.0.2.23", "dlna", "Tom & Jerry's [2JTV", "Panasonic", ""),
	dev("192.0.2.16", "sonos", "Living Room", "Sonos, Inc.", "Sonos Arc", setUpAs("arc")),
	dev("192.0.2.17", "heos", "Receiver", "Denon", "AVR-X2700H"),
	dev("192.0.2.18", "musiccast", "Study", "Yamaha Corporation", "RX-V6A"),
}

const houseText = `192.0.2.10  lg          LG webOS TV OLED83C1PVA  LG Electronics OLED83C1PVA    (set up as living)
192.0.2.11  samsung     [TV] Kitchen             Samsung QE55Q60
192.0.2.12  androidtv   Android/Google TV
192.0.2.13  androidtv   Attic TV                  BRAVIA 4K
192.0.2.20  lg          LG webOS TV              LG
192.0.2.24  samsung     The Frame                Samsung Electronics QE43LS03
192.0.2.9   dlna        Bravia                   Sony KD-55
192.0.2.14  chromecast  Den TV                   Google Chromecast
192.0.2.22  chromecast  Nest Hub                 Google Google Nest Hub
192.0.2.23  dlna        Tom & Jerry's [2JTV      Panasonic
192.0.2.16  sonos       Living Room              Sonos, Inc. Sonos Arc         (set up as arc)
192.0.2.17  heos        Receiver                 Denon AVR-X2700H
192.0.2.18  musiccast   Study                    Yamaha Corporation RX-V6A
`
