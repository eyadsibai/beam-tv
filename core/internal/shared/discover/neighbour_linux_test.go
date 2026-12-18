package discover

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"testing"
)

// neighbourAttribute builds the aligned rtattr that the Linux kernel sends in a
// neighbour message. The wire format is native-endian.
func neighbourAttribute(kind uint16, value []byte) []byte {
	n := 4 + len(value)
	data := make([]byte, (n+3)&^3)
	binary.NativeEndian.PutUint16(data[0:2], uint16(n))
	binary.NativeEndian.PutUint16(data[2:4], kind)
	copy(data[4:], value)
	return data
}

func neighbourMessage(host string, ifIndex int32, state uint16, mac []byte) syscall.NetlinkMessage {
	addr := netip.MustParseAddr(host)
	data := make([]byte, 12) // Linux's struct ndmsg
	data[0] = syscall.AF_INET
	if addr.Is6() {
		data[0] = syscall.AF_INET6
	}
	binary.NativeEndian.PutUint32(data[4:8], uint32(ifIndex))
	binary.NativeEndian.PutUint16(data[8:10], state)
	data = append(data, neighbourAttribute(1, addr.AsSlice())...) // NDA_DST
	if mac != nil {
		data = append(data, neighbourAttribute(2, mac)...) // NDA_LLADDR
	}
	return syscall.NetlinkMessage{Header: syscall.NlMsghdr{Type: syscall.RTM_NEWNEIGH}, Data: data}
}

var neighbourTestMAC = []byte{2, 0, 0x0a, 0x1b, 0xff, 0x03}

const neighbourTestMACText = "02:00:0a:1b:ff:03"

func TestNativeNeighbourStates(t *testing.T) {
	for _, host := range []string{"192.0.2.20", "2001:db8::20"} {
		t.Run(host, func(t *testing.T) {
			for _, c := range []struct {
				name  string
				state uint16
				want  string
			}{
				{"reachable", 0x02, neighbourTestMACText},
				{"stale", 0x04, neighbourTestMACText},
				{"delay", 0x08, neighbourTestMACText},
				{"probe", 0x10, neighbourTestMACText},
				{"noarp", 0x40, neighbourTestMACText},
				{"permanent", 0x80, neighbourTestMACText},
				{"none", 0, ""},
				{"incomplete", 0x01, ""},
				{"failed", 0x20, ""},
				{"failed and reachable", 0x22, ""},
			} {
				t.Run(c.name, func(t *testing.T) {
					msg := neighbourMessage(host, 4, c.state, neighbourTestMAC)
					got, found := macFromNeighbourMessages(netip.MustParseAddr(host), 0, []syscall.NetlinkMessage{msg})
					if got != c.want || !found {
						t.Errorf("got %q, found %v; want %q, found true", got, found, c.want)
					}
				})
			}
		})
	}
}

func TestNativeNeighbourMatchesAddressAndInterface(t *testing.T) {
	addr := netip.MustParseAddr("fe80::20")
	first := neighbourMessage("fe80::20", 4, 0x02, []byte{2, 1, 2, 3, 4, 5})
	second := neighbourMessage("fe80::20", 7, 0x04, neighbourTestMAC)
	other := neighbourMessage("fe80::21", 7, 0x02, []byte{2, 3, 4, 5, 6, 7})
	ipv4 := neighbourMessage("192.0.2.20", 7, 0x02, neighbourTestMAC)
	for _, c := range []struct {
		name     string
		index    int32
		messages []syscall.NetlinkMessage
		want     string
		found    bool
	}{
		{"unscoped", 0, []syscall.NetlinkMessage{other, ipv4, first, second}, "02:01:02:03:04:05", true},
		{"scoped", 7, []syscall.NetlinkMessage{other, ipv4, first, second}, neighbourTestMACText, true},
		{"unknown interface", 8, []syscall.NetlinkMessage{first, second}, "", false},
		{"no matching address", 7, []syscall.NetlinkMessage{other, ipv4}, "", false},
		{"valid after dead", 0, []syscall.NetlinkMessage{neighbourMessage("fe80::20", 4, 0x20, neighbourTestMAC), second}, neighbourTestMACText, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, found := macFromNeighbourMessages(addr, c.index, c.messages)
			if got != c.want || found != c.found {
				t.Errorf("got %q, found %v; want %q, found %v", got, found, c.want, c.found)
			}
		})
	}
}

func TestNativeNeighbourMalformedMessages(t *testing.T) {
	const host = "192.0.2.20"
	addr := netip.MustParseAddr(host)
	valid := func() syscall.NetlinkMessage { return neighbourMessage(host, 4, 0x02, neighbourTestMAC) }
	for _, c := range []struct {
		name  string
		edit  func(*syscall.NetlinkMessage)
		found bool
	}{
		{"short message", func(msg *syscall.NetlinkMessage) { msg.Data = msg.Data[:11] }, false},
		{"other message type", func(msg *syscall.NetlinkMessage) { msg.Header.Type = syscall.RTM_NEWADDR }, false},
		{"short attribute header", func(msg *syscall.NetlinkMessage) { msg.Data = msg.Data[:15] }, false},
		{"zero attribute length", func(msg *syscall.NetlinkMessage) { binary.NativeEndian.PutUint16(msg.Data[12:14], 0) }, false},
		{"length beyond message", func(msg *syscall.NetlinkMessage) { binary.NativeEndian.PutUint16(msg.Data[12:14], 1000) }, false},
		{"missing attribute padding", func(msg *syscall.NetlinkMessage) { msg.Data = msg.Data[:len(msg.Data)-1] }, false},
		{"wrong address family", func(msg *syscall.NetlinkMessage) { msg.Data[0] = syscall.AF_INET6 }, false},
		{"missing MAC", func(msg *syscall.NetlinkMessage) { *msg = neighbourMessage(host, 4, 0x02, nil) }, true},
		{"short MAC", func(msg *syscall.NetlinkMessage) { *msg = neighbourMessage(host, 4, 0x02, neighbourTestMAC[:5]) }, true},
		{"long MAC", func(msg *syscall.NetlinkMessage) { *msg = neighbourMessage(host, 4, 0x02, make([]byte, 8)) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			msg := valid()
			c.edit(&msg)
			if got, found := macFromNeighbourMessages(addr, 0, []syscall.NetlinkMessage{msg}); got != "" || found != c.found {
				t.Errorf("got %q, found %v; want empty, found %v", got, found, c.found)
			}
			if got, found := macFromNeighbourMessages(addr, 0, []syscall.NetlinkMessage{msg, valid()}); got != neighbourTestMACText || !found {
				t.Errorf("subsequent valid neighbour: got %q, found %v", got, found)
			}
		})
	}
}

func TestMACNativePreferenceAndFallback(t *testing.T) {
	original := readNeighbourMessages
	t.Cleanup(func() { readNeighbourMessages = original })
	const fallback = "02:ff:00:00:00:01"
	stub(t, "ip", "echo '192.0.2.20 dev eth0 lladdr "+fallback+" REACHABLE'\n")
	for _, c := range []struct {
		name     string
		host     string
		family   int
		messages []syscall.NetlinkMessage
		err      error
		want     string
	}{
		{"prefer IPv4", "192.0.2.20", syscall.AF_INET, []syscall.NetlinkMessage{neighbourMessage("192.0.2.20", 4, 0x02, neighbourTestMAC)}, nil, neighbourTestMACText},
		{"prefer IPv6", "2001:db8::20", syscall.AF_INET6, []syscall.NetlinkMessage{neighbourMessage("2001:db8::20", 4, 0x04, neighbourTestMAC)}, nil, neighbourTestMACText},
		{"IPv6 scope", "fe80::20%7", syscall.AF_INET6, []syscall.NetlinkMessage{neighbourMessage("fe80::20", 6, 0x02, nil), neighbourMessage("fe80::20", 7, 0x02, neighbourTestMAC)}, nil, neighbourTestMACText},
		{"known dead", "192.0.2.20", syscall.AF_INET, []syscall.NetlinkMessage{neighbourMessage("192.0.2.20", 4, 0x20, neighbourTestMAC)}, nil, ""},
		{"no entry", "192.0.2.20", syscall.AF_INET, nil, nil, fallback},
		{"unavailable", "192.0.2.20", syscall.AF_INET, nil, errors.New("can't read netlink"), fallback},
		{"name", "tv.example.invalid", 0, nil, nil, fallback},
	} {
		t.Run(c.name, func(t *testing.T) {
			called := false
			readNeighbourMessages = func(family int) ([]syscall.NetlinkMessage, error) {
				called = true
				if family != c.family {
					t.Errorf("read family %d, want %d", family, c.family)
				}
				return c.messages, c.err
			}
			if got := MAC(c.host); got != c.want {
				t.Errorf("MAC = %q, want %q", got, c.want)
			}
			if want := c.family != 0; called != want {
				t.Errorf("native lookup called = %v, want %v", called, want)
			}
		})
	}
}

func TestNativeNeighbourResolvesZoneNameBeforeNumericIndex(t *testing.T) {
	lookup, read := neighbourInterfaceByName, readNeighbourMessages
	t.Cleanup(func() { neighbourInterfaceByName, readNeighbourMessages = lookup, read })
	neighbourInterfaceByName = func(name string) (*net.Interface, error) {
		if name == "7" || name == "0" {
			return &net.Interface{Name: name, Index: 19}, nil
		}
		return nil, errors.New("no such interface")
	}
	readNeighbourMessages = func(family int) ([]syscall.NetlinkMessage, error) {
		if family != syscall.AF_INET6 {
			t.Fatalf("family %d, want IPv6", family)
		}
		return []syscall.NetlinkMessage{
			neighbourMessage("fe80::20", 7, 0x02, []byte{2, 1, 2, 3, 4, 5}),
			neighbourMessage("fe80::20", 19, 0x02, neighbourTestMAC),
		}, nil
	}
	for _, tc := range []struct {
		zone  string
		want  string
		found bool
	}{
		{"7", neighbourTestMACText, true},  // interface named 7, with index 19
		{"0", neighbourTestMACText, true},  // also a name, despite zero not being an index
		{"19", neighbourTestMACText, true}, // numeric index, no matching name
		{"unknown", "", false},
	} {
		t.Run(tc.zone, func(t *testing.T) {
			if got, found := nativeMAC("fe80::20%" + tc.zone); got != tc.want || found != tc.found {
				t.Errorf("native MAC = %q, found %v; want %q, found %v", got, found, tc.want, tc.found)
			}
		})
	}
}
