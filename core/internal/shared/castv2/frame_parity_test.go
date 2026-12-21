package castv2

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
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
	// the error's words, as test_cast_sim.py checked them ("no version", "truncated")
	fails := func(what string, data []byte, want string) {
		t.Helper()
		_, err := Decode(data)
		if err == nil || err.Error() != want || !errors.Is(err, errMessage) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
	}
	if !bytes.HasPrefix(full, []byte{0x08, 0x00}) {
		t.Fatalf("the version isn't first: %x", full[:2])
	}
	fails("no version", full[2:], "not a CastMessage: no field 1")
	// unknown fixed64 (field 9) and fixed32 (field 10) fields are skipped whole...
	whole := append(append(bytes.Clone(full), 0x49), make([]byte, 8)...)
	whole = append(append(whole, 0x55), make([]byte, 4)...)
	if got, err := Decode(whole); err != nil || got.Payload != "{}" || got.Source != "s" {
		t.Errorf("fixed-width fields skipped: %+v %v", got, err)
	}
	// ...and one cut short is an error, not a short read
	for _, tail := range [][]byte{{0x49}, {0x55}, append([]byte{0x49}, make([]byte, 7)...), append([]byte{0x55}, make([]byte, 3)...)} {
		fails(fmt.Sprintf("tail %x", tail), append(bytes.Clone(full), tail...), "not a CastMessage: a field cut short")
	}
	// A known string field with a varint wire type is an error even when
	// every other required field is present.
	fails("source ID as a varint", append(bytes.Clone(full), 0x10, 0x05), "not a CastMessage: field 2 isn't length-delimited")
}
