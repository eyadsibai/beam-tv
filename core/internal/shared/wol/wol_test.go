package wol

import (
	"bytes"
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
		"192.168.1.20": {"192.168.1.255", "255.255.255.255"},
		"tv.local":     {"255.255.255.255"},
		"":             {"255.255.255.255"},
	} {
		if got := Targets(host); !reflect.DeepEqual(got, want) {
			t.Errorf("Targets(%q) = %q, want %q", host, got, want)
		}
	}
}
