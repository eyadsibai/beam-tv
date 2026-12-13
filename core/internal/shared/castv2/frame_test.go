package castv2

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// golden are the frames pychromecast's own protobuf encoder made (tests/sim/make_cast_frames.py),
// which tests/sim/cast_sim.py is held to as well: two encoders written by hand, one answer.
type golden struct {
	Name    string
	Message struct {
		Version     int
		Source      string
		Dest        string
		Namespace   string
		PayloadType int `json:"payload_type"`
		Payload     *string
		Binary      string
	}
	Frame string
}

func goldenFrames(t *testing.T) []golden {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "tests", "sim", "cast_frames.json"))
	if err != nil {
		t.Fatal(err)
	}
	var g []golden
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	if len(g) < 10 {
		t.Fatalf("only %d golden frames", len(g))
	}
	return g
}

func (g golden) message(t *testing.T) Message {
	m := Message{Version: g.Message.Version, Source: g.Message.Source, Dest: g.Message.Dest,
		Namespace: g.Message.Namespace, PayloadType: PayloadType(g.Message.PayloadType)}
	if g.Message.Payload != nil {
		m.Payload = *g.Message.Payload
	}
	if m.PayloadType == Binary {
		b, err := hex.DecodeString(g.Message.Binary)
		if err != nil {
			t.Fatal(err)
		}
		m.Binary = b
	}
	return m
}

func TestGoldenFrames(t *testing.T) {
	for _, g := range goldenFrames(t) {
		want, _ := hex.DecodeString(g.Frame)
		m := g.message(t)
		got, err := m.Frame()
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: encoded\n%x (%v)\nwant\n%x", g.Name, got, err, want)
		}
		back, err := ReadFrame(bytes.NewReader(want))
		if err != nil {
			t.Errorf("%s: %v", g.Name, err)
			continue
		}
		if back.Source != m.Source || back.Dest != m.Dest || back.Namespace != m.Namespace ||
			back.PayloadType != m.PayloadType || back.Payload != m.Payload || !bytes.Equal(back.Binary, m.Binary) {
			t.Errorf("%s: decoded %+v, want %+v", g.Name, back, m)
		}
	}
}

func TestBadFrames(t *testing.T) {
	good, _ := Message{Source: Sender, Dest: Platform, Namespace: NSReceiver, Payload: `{"type":"GET_STATUS"}`}.Frame()
	body := good[4:]
	for name, data := range map[string][]byte{
		"cut short":           body[:len(body)-3],
		"no namespace":        {0x08, 0x00, 0x12, 0x01, 'a', 0x1a, 0x01, 'b', 0x28, 0x00},
		"bad wire type":       {0x0b},
		"varint too long":     bytes.Repeat([]byte{0xff}, 11),
		"varint past 64 bits": append([]byte{0x08}, append(bytes.Repeat([]byte{0x80}, 9), 0x02)...),
		"length past end":     {0x12, 0x7f, 'a'},
		"varint as string":    {0x0a, 0x00},
	} {
		if _, err := Decode(data); !errors.Is(err, errMessage) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// every field there, the source not UTF-8: refused for that, not for something before it
	notUTF8 := []byte{0x08, 0x00, 0x12, 0x01, 0xff, 0x1a, 0x01, 'b', 0x22, 0x01, 'c', 0x28, 0x00, 0x32, 0x00}
	if _, err := Decode(notUTF8); !errors.Is(err, errMessage) || !strings.Contains(err.Error(), "field 2 isn't UTF-8") {
		t.Errorf("text not UTF-8: %v", err)
	}
	notUTF8[4] = 'a'
	if _, err := Decode(notUTF8); err != nil {
		t.Errorf("the same, UTF-8: %v", err)
	}
	// a frame whose length is past the limit is refused before it's read
	head := []byte{0, 1, 0, 1}
	if _, err := ReadFrame(bytes.NewReader(head)); !errors.Is(err, errFrame) {
		t.Errorf("long frame: %v", err)
	}
	// and a frame cut short is an unexpected EOF
	if _, err := ReadFrame(bytes.NewReader(good[:len(good)-1])); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("cut frame: %v", err)
	}
	if _, err := (Message{Payload: string(make([]byte, MaxFrame))}).Frame(); !errors.Is(err, errFrame) {
		t.Errorf("long message: %v", err)
	}
}

// The longest varint there is, all 64 bits, still reads; the tenth byte has one bit.
func TestLongestVarint(t *testing.T) {
	data := append(bytes.Repeat([]byte{0xff}, 9), 0x01)
	if n, next, err := readVarint(data, 0); n != 1<<64-1 || next != 10 || err != nil {
		t.Errorf("%d %d %v", n, next, err)
	}
	data[9] = 0x02
	if _, _, err := readVarint(data, 0); !errors.Is(err, errMessage) {
		t.Errorf("a 65th bit: %v", err)
	}
}

// Fields CastMessage doesn't have are skipped, as protobuf does.
func TestUnknownFieldsSkipped(t *testing.T) {
	m := Message{Source: Sender, Dest: Platform, Namespace: NSReceiver, Payload: "{}"}
	data := append(m.Encode(), 0x40, 0x05, 0x4a, 0x02, 'h', 'i', 0x51, 1, 2, 3, 4, 5, 6, 7, 8, 0x5d, 1, 2, 3, 4)
	got, err := Decode(data)
	if err != nil || got.Payload != "{}" || got.Namespace != NSReceiver {
		t.Errorf("%+v %v", got, err)
	}
}

func FuzzFrame(f *testing.F) {
	for _, s := range []string{"", "{}", `{"type":"PING"}`} {
		f.Add(Sender, Platform, NSHeartbeat, s, false)
	}
	f.Add("a", "b", "c", "\x00\x01", true)
	f.Fuzz(func(t *testing.T, src, dest, ns, payload string, binary bool) {
		m := Message{Source: src, Dest: dest, Namespace: ns, Payload: payload}
		if binary {
			m = Message{Source: src, Dest: dest, Namespace: ns, PayloadType: Binary, Binary: []byte(payload)}
		}
		frame, err := m.Frame()
		if err != nil {
			return
		}
		back, err := ReadFrame(bytes.NewReader(frame))
		valid := func(s string) bool { return bytes.Equal([]byte(s), []byte(string([]rune(s)))) }
		if !valid(src) || !valid(dest) || !valid(ns) || !binary && !valid(payload) {
			if err == nil {
				t.Fatalf("text that isn't UTF-8 decoded: %+v", back)
			}
			return
		}
		if err != nil || back.Source != src || back.Dest != dest || back.Namespace != ns ||
			back.PayloadType != m.PayloadType || back.Payload != m.Payload || !bytes.Equal(back.Binary, m.Binary) {
			t.Fatalf("%+v -> %+v (%v)", m, back, err)
		}
		// and anything at all decodes or fails, never panics
		Decode([]byte(payload))
	})
}
