// Package castv2 is a Google Cast (CASTV2) sender: what Beam needs to drive a Chromecast,
// a Google TV or an Android TV with Chromecast built-in, a Nest display. It speaks the
// protocol pychromecast speaks: one TLS connection to the device's port 8009, carrying
// CastMessages (frame.go) on a virtual connection per destination (the device itself,
// "receiver-0", and each app's transport), with a heartbeat (conn.go); the receiver,
// media and YouTube MDX namespaces on top (receiver.go, media.go, mdx.go); and the
// device's name and model from its eureka_info page (eureka.go).
//
// It's the standard library only: CastMessage, the protocol's one protobuf message, is
// written and read by hand here, held byte for byte to frames pychromecast's own encoder
// made (tests/sim/cast_frames.json).
package castv2

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// MaxFrame is the longest message a frame may carry, in bytes (as the receiver's own limit).
const MaxFrame = 64 * 1024

// PayloadType says which payload a Message carries.
type PayloadType int

const (
	// String is a payload of text: JSON, in every namespace Beam uses.
	String PayloadType = 0
	// Binary is a payload of bytes (device authentication's).
	Binary PayloadType = 1
)

// Message is a CastMessage:
//
//	message CastMessage {
//	  required ProtocolVersion protocol_version = 1;  // CASTV2_1_0 = 0
//	  required string source_id = 2;
//	  required string destination_id = 3;
//	  required string namespace = 4;
//	  required PayloadType payload_type = 5;          // STRING = 0, BINARY = 1
//	  optional string payload_utf8 = 6;
//	  optional bytes payload_binary = 7;
//	}
type Message struct {
	Version     int // 0, CASTV2_1_0
	Source      string
	Dest        string
	Namespace   string
	PayloadType PayloadType
	Payload     string // payload_utf8, with PayloadType String
	Binary      []byte // payload_binary, with PayloadType Binary
}

// Protobuf's wire types: a field's key is its number << 3 | its wire type.
const (
	wireVarint = 0
	wire64     = 1
	wireBytes  = 2
	wire32     = 5
)

// Encode is m as protobuf writes it: its fields in number order, the payload that goes
// with its type (a String payload even when it's empty, as proto2 writes a field that's set).
func (m Message) Encode() []byte {
	var b []byte
	b = appendVarint(b, 1<<3|wireVarint)
	b = appendVarint(b, uint64(m.Version))
	for _, f := range []struct {
		n int
		s string
	}{{2, m.Source}, {3, m.Dest}, {4, m.Namespace}} {
		b = appendBytes(b, f.n, []byte(f.s))
	}
	b = appendVarint(b, 5<<3|wireVarint)
	b = appendVarint(b, uint64(m.PayloadType))
	if m.PayloadType == Binary {
		b = appendBytes(b, 7, m.Binary)
	} else {
		b = appendBytes(b, 6, []byte(m.Payload))
	}
	return b
}

func appendVarint(b []byte, n uint64) []byte {
	for n >= 0x80 {
		b = append(b, byte(n)|0x80)
		n >>= 7
	}
	return append(b, byte(n))
}

func appendBytes(b []byte, field int, v []byte) []byte {
	b = appendVarint(b, uint64(field)<<3|wireBytes)
	b = appendVarint(b, uint64(len(v)))
	return append(b, v...)
}

// errMessage is a CastMessage that isn't one.
var errMessage = errors.New("not a CastMessage")

func badMessage(why string) error { return fmt.Errorf("%w: %s", errMessage, why) }

func readVarint(data []byte, i int) (uint64, int, error) {
	var n uint64
	for shift := 0; ; shift += 7 {
		if shift > 63 {
			return 0, i, badMessage("a varint too long")
		}
		if i >= len(data) {
			return 0, i, badMessage("a varint cut short")
		}
		c := data[i]
		i++
		if shift == 63 && c > 1 {
			return 0, i, badMessage("a varint past 64 bits") // the tenth byte has room for one bit
		}
		n |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return n, i, nil
		}
	}
}

// Decode reads a CastMessage. Fields it doesn't know are skipped, as protobuf does; one of
// the required fields missing, a field of the wrong wire type, text that isn't UTF-8, or
// bytes cut short are an error.
func Decode(data []byte) (Message, error) {
	var m Message
	seen := map[int]bool{}
	for i := 0; i < len(data); {
		key, next, err := readVarint(data, i)
		if err != nil {
			return m, err
		}
		i = next
		field, wire := key>>3, int(key&7)
		var num uint64
		var raw []byte
		switch wire {
		case wireVarint:
			if num, i, err = readVarint(data, i); err != nil {
				return m, err
			}
		case wireBytes:
			var size uint64
			if size, i, err = readVarint(data, i); err != nil {
				return m, err
			}
			if size > uint64(len(data)-i) {
				return m, badMessage("a field cut short")
			}
			raw, i = data[i:i+int(size)], i+int(size)
		case wire64, wire32:
			size := 8
			if wire == wire32 {
				size = 4
			}
			if size > len(data)-i {
				return m, badMessage("a field cut short")
			}
			i += size
		default:
			return m, badMessage(fmt.Sprintf("wire type %d", wire))
		}
		if field < 1 || field > 7 {
			continue // not one of CastMessage's
		}
		isText := field >= 2 && field <= 4 || field == 6
		switch {
		case (field == 1 || field == 5) && wire != wireVarint:
			return m, badMessage(fmt.Sprintf("field %d isn't a varint", field))
		case (isText || field == 7) && wire != wireBytes:
			return m, badMessage(fmt.Sprintf("field %d isn't length-delimited", field))
		case isText && !utf8.Valid(raw):
			return m, badMessage(fmt.Sprintf("field %d isn't UTF-8", field))
		}
		seen[int(field)] = true
		switch field {
		case 1:
			m.Version = int(num)
		case 2:
			m.Source = string(raw)
		case 3:
			m.Dest = string(raw)
		case 4:
			m.Namespace = string(raw)
		case 5:
			m.PayloadType = PayloadType(num)
		case 6:
			m.Payload = string(raw)
		case 7:
			m.Binary = append([]byte{}, raw...)
		}
	}
	for _, f := range []int{1, 2, 3, 4, 5} {
		if !seen[f] {
			return m, badMessage(fmt.Sprintf("no field %d", f))
		}
	}
	return m, nil
}

// errFrame is a frame longer than MaxFrame.
var errFrame = fmt.Errorf("a frame longer than %d bytes", MaxFrame)

// Frame is m as it goes on the wire: its length (4 bytes, big-endian), then m.
func (m Message) Frame() ([]byte, error) {
	body := m.Encode()
	if len(body) > MaxFrame {
		return nil, errFrame
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...), nil
}

// ReadFrame reads one framed message from r.
func ReadFrame(r io.Reader) (Message, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return Message{}, err
	}
	size := binary.BigEndian.Uint32(head[:])
	if size > MaxFrame {
		return Message{}, errFrame
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return Message{}, err
	}
	return Decode(body)
}
