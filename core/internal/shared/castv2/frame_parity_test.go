package castv2

import (
	"bytes"
	"encoding/hex"
	"math/rand"
	"slices"
	"strconv"
	"testing"
)

// The original independent Python codec was tested with these shapes in
// tests/test_cast_sim.py. This preserves those cases when the simulator and
// sender share the golden-proven Go codec.
func TestGoldenFrameCoverage(t *testing.T) {
	frames := goldenFrames(t)
	var names []string
	var sizes = map[string]int{}
	for _, g := range frames {
		names = append(names, g.Name)
		if g.Message.Payload != nil {
			sizes[g.Name] = len(*g.Message.Payload)
		}
	}
	for _, need := range []string{"connect", "ping", "receiver_status", "load", "binary", "long_payload", "huge_payload"} {
		if !slices.Contains(names, need) {
			t.Errorf("no %s frame", need)
		}
	}
	if sizes["ping"] >= 128 || sizes["long_payload"] < 128 || sizes["long_payload"] >= 16384 ||
		sizes["huge_payload"] < 16384 || sizes["huge_payload"] >= MaxFrame {
		t.Errorf("the golden payload lengths no longer cover one, two and three byte varints: %v", sizes)
	}
}

func TestCodecRandomRoundTrips(t *testing.T) {
	rng := rand.New(rand.NewSource(101))
	alphabet := []rune("abé—{}\"")
	dests := []string{"receiver-0", "web-7"}
	namespaces := []string{NSReceiver, NSMedia, NSHeartbeat}
	for range 300 {
		text := make([]rune, rng.Intn(3000))
		for i := range text {
			text[i] = alphabet[rng.Intn(len(alphabet))]
		}
		m := Message{Source: "sender-" + strconv.Itoa(rng.Intn(1000)), Dest: dests[rng.Intn(len(dests))],
			Namespace: namespaces[rng.Intn(len(namespaces))], Payload: string(text)}
		got, err := Decode(m.Encode())
		if err != nil || got.Source != m.Source || got.Dest != m.Dest || got.Namespace != m.Namespace ||
			got.Payload != m.Payload || got.Version != m.Version || got.PayloadType != m.PayloadType {
			t.Fatal("round trip failed", err)
		}
	}
}

func TestCodecTruncatedAndFixedWidthFields(t *testing.T) {
	raw, err := hex.DecodeString(goldenFrames(t)[0].Frame)
	if err != nil {
		t.Fatal(err)
	}
	body := raw[4:]
	for _, cut := range []int{1, 5, len(body) / 2, len(body) - 1} {
		if _, err := Decode(body[:cut]); err == nil {
			t.Errorf("accepted body cut to %d bytes", cut)
		}
	}
	m := Message{Source: "s", Dest: "d", Namespace: "n", Payload: "{}"}
	full := m.Encode()
	if _, err := Decode(full[2:]); err == nil {
		t.Error("accepted missing version")
	}
	for _, tail := range [][]byte{{0x49}, {0x55}, append([]byte{0x49}, make([]byte, 7)...), append([]byte{0x55}, make([]byte, 3)...)} {
		if _, err := Decode(append(bytes.Clone(full), tail...)); err == nil {
			t.Errorf("accepted truncated fixed-width field %x", tail)
		}
	}
	// A known string field with a varint wire type is an error even when
	// every other required field is present.
	if _, err := Decode(append(bytes.Clone(full), 0x10, 0x05)); err == nil {
		t.Error("accepted source ID as a varint")
	}
}
