//go:build linux || darwin

package setup

import (
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The devices, as ../discover has them (its discover_test.go).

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

	var txt []byte
	for _, s := range []string{"id=" + c.uid, "md=" + c.model, "fn=" + c.name, "ca=" + c.caps} {
		txt = append(append(txt, byte(len(s))), s...)
	}
	srv := append([]byte{0, 0, 0, 0, byte(c.port >> 8), byte(c.port)}, dnsName("cast.local")...)
	head := []byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 2}
	return slices.Concat(head, dnsRecord(dnsName(service), 12, inst), dnsRecord(inst, 16, txt), dnsRecord(inst, 33, srv))
}

// dnsRecord is one record of an mDNS answer.
func dnsRecord(owner []byte, kind uint16, data []byte) []byte {
	b := binary.BigEndian.AppendUint16(slices.Clone(owner), kind)
	b = binary.BigEndian.AppendUint16(b, 1)
	b = binary.BigEndian.AppendUint32(b, 120)
	b = binary.BigEndian.AppendUint16(b, uint16(len(data)))
	return append(b, data...)
}

func or(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	return s
}

func castDevice(ip string, c cast) contract.Device {
	return contract.Device{IP: ip, MDNS: [][]byte{c.answer()}}
}

// The house's devices that the tests set up.
var (
	bravia     = upnp("192.0.2.9", renderer, page(description("Bravia", "Sony", "KD-55")))
	chromecast = castDevice("192.0.2.14", cast{})
	arc        = upnp("192.0.2.16", renderer, page(describe("192.0.2.16 - Sonos Arc", "Sonos, Inc.", "Sonos Arc",
		"<roomName>Living Room</roomName>", "AVTransport", "RenderingControl")))
	kit = upnp("192.0.2.18", renderer, page(describe("Kit", "Yamaha Corporation", "MusicCast 20",
		"<yamaha:X_device><yamaha:X_yxcControlURL>/YamahaExtendedControl/v1/</yamaha:X_yxcControlURL></yamaha:X_device>",
		"AVTransport", "RenderingControl")))
	den = upnp("192.0.2.17", heosST, page(description("Den", "Denon", "AVR")))
)
