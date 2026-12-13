package pbwire

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
)

func h(s string) []byte {
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		panic(err)
	}
	return b
}

// The encodings protobuf's own documentation gives, and a few edges.
func TestWriting(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  []byte
		want string
	}{
		{"varint 150 (the docs' example)", AppendUint(nil, 1, 150), "08 96 01"},
		{"string 'testing'", AppendString(nil, 2, "testing"), "12 07 74 65 73 74 69 6e 67"},
		{"a set proto2 field of 0", AppendUint(nil, 1, 0), "08 00"},
		{"bool true", AppendBool(nil, 3, true), "18 01"},
		{"bool false (proto2)", AppendBool(nil, 3, false), "18 00"},
		{"int32 -1 is ten bytes", AppendInt(nil, 1, -1), "08 ff ff ff ff ff ff ff ff ff 01"},
		{"a field number past 15 takes two bytes", AppendUint(nil, 16, 1), "80 01 01"},
		{"field 90, as the app link request is", AppendBytes(nil, 90, nil), "d2 05 00"},
		{"an empty message field is still written", AppendBytes(nil, 40, nil), "c2 02 00"},
		{"proto3 leaves 0 out", AppendUint3(nil, 1, 0), ""},
		{"proto3 writes 7", AppendUint3(nil, 1, 7), "08 07"},
		{"proto3 leaves false out", AppendBool3(nil, 1, false), ""},
		{"proto3 leaves an empty string out", AppendString3(nil, 1, ""), ""},
		{"proto3 leaves int 0 out", AppendInt3(nil, 1, 0), ""},
		{"a frame of 3 bytes", AppendFrame(nil, h("08 96 01")), "03 08 96 01"},
		{"a frame of 200 bytes has a two-byte length", AppendFrame(nil, make([]byte, 200))[:2], "c8 01"},
	} {
		if g := hex.EncodeToString(tc.got); g != strings.ReplaceAll(tc.want, " ", "") {
			t.Errorf("%s: %s, want %s", tc.name, g, tc.want)
		}
	}
}

func TestReading(t *testing.T) {
	// field 1 varint 150, field 2 "testing", field 3 a message {1: 5}, field 1 again (7),
	// a fixed64 and a fixed32 (skipped), field 4 twice (repeated)
	msg := h("08 96 01 12 07 74 65 73 74 69 6e 67 1a 02 08 05 08 07 29 0102030405060708 35 01020304 22 01 61 22 01 62")
	m, err := Parse(msg)
	if err != nil {
		t.Fatal(err)
	}
	if m.Uint(1) != 7 {
		t.Errorf("a scalar that came twice is its last value: %d", m.Uint(1))
	}
	if m.String(2) != "testing" || !m.Has(2) || m.Has(9) || m.Uint(9) != 0 || m.Bytes(9) != nil {
		t.Errorf("fields: %+v", m)
	}
	sub, ok, err := m.Message(3)
	if err != nil || !ok || sub.Uint(1) != 5 {
		t.Errorf("message field: %+v %v %v", sub, ok, err)
	}
	if _, ok, _ := m.Message(9); ok {
		t.Error("an absent message field")
	}
	if all := m.All(4); len(all) != 2 || string(all[0].Raw) != "a" || string(all[1].Raw) != "b" {
		t.Errorf("repeated: %+v", all)
	}
	if len(m.All(5)) != 0 || len(m.All(6)) != 0 {
		t.Error("the fixed fields are skipped")
	}
	if m.Uint(2) != 0 || m.Bytes(1) != nil {
		t.Error("a field read as the wrong type is its zero value")
	}
	if v, _ := Parse(h("08 ff ff ff ff ff ff ff ff ff 01")); v.Int32(1) != -1 {
		t.Errorf("int32 -1: %d", v.Int32(1))
	}
	if v, _ := Parse(h("08 01")); !v.Bool(1) {
		t.Error("bool")
	}
	if m, err := Parse(nil); err != nil || len(m) != 0 {
		t.Error("an empty message")
	}
}

func TestMalformed(t *testing.T) {
	for name, b := range map[string]string{
		"a truncated varint":           "08 96",
		"a length past the end":        "12 07 74 65",
		"a key with no end":            "ff",
		"field number 0":               "00 01",
		"wire type 3 (a group)":        "0b",
		"wire type 7":                  "0f",
		"a varint over 64 bits":        "08 ff ff ff ff ff ff ff ff ff ff 01",
		"a truncated fixed64":          "09 01 02",
		"a truncated fixed32":          "0d 01",
		"a huge length":                "12 ff ff ff ff 0f",
		"a field number over 2^29 - 1": "80 80 80 80 10 00",
	} {
		if _, err := Parse(h(b)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	m, _ := Parse(h("1a 01 08")) // a whole field 3, whose own content is a cut-off varint
	if _, ok, err := m.Message(3); !ok || err == nil {
		t.Errorf("a message field that doesn't parse: %v %v", ok, err)
	}
}

func TestFrames(t *testing.T) {
	var stream []byte
	long := bytes.Repeat([]byte{0x2a}, 300)
	stream = AppendFrame(stream, h("08 01"))
	stream = AppendFrame(stream, nil)
	stream = AppendFrame(stream, long)
	r := bufio.NewReader(bytes.NewReader(stream))
	for i, want := range [][]byte{h("08 01"), {}, long} {
		got, err := ReadFrame(r, 1024)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("frame %d: %x %v", i, got, err)
		}
	}
	if _, err := ReadFrame(r, 1024); err != io.EOF {
		t.Errorf("after the last frame: %v, want EOF", err)
	}

	if _, err := ReadFrame(bufio.NewReader(bytes.NewReader(AppendFrame(nil, long))), 299); !errors.Is(err, ErrTooLong) {
		t.Errorf("over the limit: %v", err)
	}
	if _, err := ReadFrame(bufio.NewReader(bytes.NewReader(h("05 08 01"))), 1024); err != io.ErrUnexpectedEOF {
		t.Errorf("a frame cut short: %v", err)
	}
	if m, err := ReadFrame(bufio.NewReader(bytes.NewReader(h("ff ff ff ff ff ff ff ff ff ff 01 00"))), 1024); err == nil ||
		errors.Is(err, ErrTooLong) || err == io.EOF || m != nil {
		t.Errorf("a length past 64 bits: %x %v", m, err)
	}
	if _, err := ReadFrame(bufio.NewReader(bytes.NewReader(h("01 08"))), -1); err == nil {
		t.Error("a negative limit")
	}
	// a frame claiming the whole limit, with only a little of it there: an error, not a
	// buffer that big made first
	if _, err := ReadFrame(bufio.NewReader(bytes.NewReader(h("80 80 80 02 08 01"))), 1<<30); err != io.ErrUnexpectedEOF {
		t.Errorf("a claimed length the stream doesn't have: %v", err)
	}
	if _, err := ReadFrame(bufio.NewReader(bytes.NewReader(h("05"))), 1024); err != io.ErrUnexpectedEOF {
		t.Errorf("a length and nothing after it: %v", err)
	}
	if _, err := ReadFrame(bufio.NewReader(bytes.NewReader(h("ac"))), 1024); err != io.ErrUnexpectedEOF {
		t.Errorf("a length cut short: %v", err)
	}
}

// A frame read a byte at a time, the length split across reads, as a TLS record can split it.
func TestAFrameInPieces(t *testing.T) {
	msg := bytes.Repeat([]byte{7}, 200)
	r := bufio.NewReaderSize(iotestOneByte{bytes.NewReader(AppendFrame(nil, msg))}, 16)
	got, err := ReadFrame(r, 1024)
	if err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("%x %v", got, err)
	}
}

type iotestOneByte struct{ r io.Reader }

func (o iotestOneByte) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}
