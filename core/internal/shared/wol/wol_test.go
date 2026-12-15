package wol

import (
	"bytes"
	"errors"
	"net"
	"reflect"
	"testing"
)

// Send itself isn't run here: it broadcasts on whatever network this computer is on.
func TestPacket(t *testing.T) {
	p, err := Packet("AA:bb-cc.dd:ee:0f")
	if err != nil {
		t.Fatal(err)
	}
	mac := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0x0f}
	want := append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...)
	if !bytes.Equal(p, want) {
		t.Errorf("packet % x", p)
	}
	if _, err := Packet("aa:bb:cc"); err == nil || err.Error() != "invalid MAC address: 'aa:bb:cc'" {
		t.Errorf("a short MAC: %v", err)
	}
}

func TestTargets(t *testing.T) {
	for host, want := range map[string][]string{
		"192.168.1.20":   {"192.168.1.255", "255.255.255.255"},
		"tv.local":       {"255.255.255.255"},
		"lg.tv.home.lan": {"255.255.255.255"}, // three dots, but a host name
		"":               {"255.255.255.255"},
		// an address written as the C library and Beam's dialer read it (#333)
		"3232235796":     {"192.168.1.255", "255.255.255.255"},
		"192.168.276":    {"192.168.1.255", "255.255.255.255"},
		"0xc0.0xa8.1.20": {"192.168.1.255", "255.255.255.255"},
		"127.1":          {"127.0.0.255", "255.255.255.255"},
		"2130706433":     {"127.0.0.255", "255.255.255.255"},
		"::1":            {"255.255.255.255"}, // IPv6 has no broadcast
	} {
		if got := Targets(host); !reflect.DeepEqual(got, want) {
			t.Errorf("Targets(%q) = %q, want %q", host, got, want)
		}
	}
}

// recorder stands in for Send's socket and notes every packet.
type recorder struct{ sent []string }

func (r *recorder) WriteTo(p []byte, addr net.Addr) (int, error) {
	r.sent = append(r.sent, addr.String())
	return len(p), nil
}
func (r *recorder) Close() error { return nil }

func record(t *testing.T) *recorder {
	r := &recorder{}
	old := openSocket
	openSocket = func() (packetWriter, error) { return r, nil }
	t.Cleanup(func() { openSocket = old })
	return r
}

// With BEAM_NO_DISCOVERY (on in every go test), a TV on the network gets no packet: every
// target is past loopback, so nothing is written and Send says why. A TV on loopback still
// gets its /24 broadcast, which stays on this machine.
func TestSendSkipsTheNetworkWhenDiscoveryIsOff(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	t.Setenv("BEAM_TEST_NO_WOL", "")
	r := record(t)
	if err := Send("aa:bb:cc:dd:ee:0f", "192.0.2.20"); !errors.Is(err, ErrSuppressed) {
		t.Fatalf("a TV on the network: %v, want ErrSuppressed", err)
	}
	if len(r.sent) != 0 {
		t.Fatalf("sent %q with discovery off", r.sent)
	}
	if err := Send("aa:bb:cc:dd:ee:0f", "127.0.0.9"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"127.0.0.255:9", "127.0.0.255:7"}; !reflect.DeepEqual(r.sent, want) {
		t.Errorf("a TV on loopback: sent %q, want %q", r.sent, want)
	}
	if err := Send("aa:bb", "127.0.0.9"); err == nil {
		t.Error("a bad MAC is still refused")
	}
}

func TestSendWithDiscoveryOn(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	t.Setenv("BEAM_TEST_NO_WOL", "")
	r := record(t) // the recorder, never a real socket: nothing goes out
	if err := Send("aa:bb:cc:dd:ee:0f", "192.0.2.20"); err != nil {
		t.Fatal(err)
	}
	want := []string{"192.0.2.255:9", "192.0.2.255:7", "255.255.255.255:9", "255.255.255.255:7"}
	if !reflect.DeepEqual(r.sent, want) {
		t.Errorf("sent %q, want %q", r.sent, want)
	}
}
