// Package pbwire is as much of the protocol buffers wire format as a hand-written message
// needs: varint and length-delimited fields out, a field list in, and messages framed by a
// varint length on a stream (as Google's TV remote protocol sends them). No reflection and
// no generated code: a message's fields are written in the order its proto declares them,
// which is the order the reference encoders use, so the bytes come out the same.
package pbwire

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Wire types this package reads and writes. The 64- and 32-bit fixed types are skipped when
// read (no message here uses them) and never written.
const (
	Varint  = 0
	Fixed64 = 1
	Bytes   = 2
	Fixed32 = 5
)

// ---------- writing ----------

// AppendTag appends a field's key: its number and wire type.
func AppendTag(b []byte, num, wireType int) []byte {
	return binary.AppendUvarint(b, uint64(num)<<3|uint64(wireType))
}

// AppendUint appends a varint field, whatever its value (proto2's explicit presence: a
// field that's set is written even when it's 0).
func AppendUint(b []byte, num int, v uint64) []byte {
	return binary.AppendUvarint(AppendTag(b, num, Varint), v)
}

// AppendInt appends an int32 or int64 field: a negative number is written as its 64-bit
// two's complement (ten bytes), as protobuf does.
func AppendInt(b []byte, num int, v int64) []byte { return AppendUint(b, num, uint64(v)) }

// AppendBool appends a bool field.
func AppendBool(b []byte, num int, v bool) []byte {
	if v {
		return AppendUint(b, num, 1)
	}
	return AppendUint(b, num, 0)
}

// AppendBytes appends a length-delimited field: bytes, a string or a message.
func AppendBytes(b []byte, num int, v []byte) []byte {
	b = AppendTag(b, num, Bytes)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}

// AppendString appends a string field.
func AppendString(b []byte, num int, v string) []byte {
	b = AppendTag(b, num, Bytes)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}

// Proto3 leaves a scalar out when it's the zero value. These append only a value that
// isn't.

// AppendUint3 appends v unless it's 0.
func AppendUint3(b []byte, num int, v uint64) []byte {
	if v == 0 {
		return b
	}
	return AppendUint(b, num, v)
}

// AppendInt3 appends v unless it's 0.
func AppendInt3(b []byte, num int, v int64) []byte {
	if v == 0 {
		return b
	}
	return AppendInt(b, num, v)
}

// AppendBool3 appends v unless it's false.
func AppendBool3(b []byte, num int, v bool) []byte {
	if !v {
		return b
	}
	return AppendBool(b, num, v)
}

// AppendString3 appends v unless it's empty.
func AppendString3(b []byte, num int, v string) []byte {
	if v == "" {
		return b
	}
	return AppendString(b, num, v)
}

// ---------- reading ----------

// ErrMalformed is a message that doesn't parse: a truncated field, a varint past 64 bits,
// a field number of 0, or a wire type this format doesn't have.
var ErrMalformed = errors.New("malformed protobuf")

// Field is one field as it came: its number, its wire type, and its value (Uint for a
// varint, Raw for a length-delimited field).
type Field struct {
	Num  int
	Type int
	Uint uint64
	Raw  []byte
}

// Message is a message's fields, in the order they came. A field that came more than once
// is there more than once: Get takes the last (as protobuf does for a scalar), All takes
// them all (a repeated field).
type Message []Field

// Parse reads a message's fields. The fixed-width types are skipped; groups (wire types 3
// and 4, long deprecated) are malformed.
func Parse(b []byte) (Message, error) {
	var m Message
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return nil, fmt.Errorf("%w: a field's key", ErrMalformed)
		}
		b = b[n:]
		f := Field{Num: int(key >> 3), Type: int(key & 7)}
		if key>>3 == 0 || key>>3 > 1<<29-1 {
			return nil, fmt.Errorf("%w: field number %d", ErrMalformed, key>>3)
		}
		switch f.Type {
		case Varint:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return nil, fmt.Errorf("%w: field %d's varint", ErrMalformed, f.Num)
			}
			f.Uint, b = v, b[n:]
		case Bytes:
			l, n := binary.Uvarint(b)
			if n <= 0 || l > uint64(len(b)-n) {
				return nil, fmt.Errorf("%w: field %d's length", ErrMalformed, f.Num)
			}
			f.Raw, b = b[n:n+int(l)], b[n+int(l):]
		case Fixed64:
			if len(b) < 8 {
				return nil, fmt.Errorf("%w: field %d", ErrMalformed, f.Num)
			}
			b = b[8:]
			continue
		case Fixed32:
			if len(b) < 4 {
				return nil, fmt.Errorf("%w: field %d", ErrMalformed, f.Num)
			}
			b = b[4:]
			continue
		default:
			return nil, fmt.Errorf("%w: wire type %d", ErrMalformed, f.Type)
		}
		m = append(m, f)
	}
	return m, nil
}

// Get is the last field numbered num, if there's one.
func (m Message) Get(num int) (Field, bool) {
	for i := len(m) - 1; i >= 0; i-- {
		if m[i].Num == num {
			return m[i], true
		}
	}
	return Field{}, false
}

// Has says whether the message has field num (a message field that's set, even if empty).
func (m Message) Has(num int) bool {
	_, ok := m.Get(num)
	return ok
}

// All is every field numbered num, in order: a repeated field.
func (m Message) All(num int) []Field {
	var out []Field
	for _, f := range m {
		if f.Num == num {
			out = append(out, f)
		}
	}
	return out
}

// Uint is varint field num (0 when it isn't there, or isn't a varint).
func (m Message) Uint(num int) uint64 {
	if f, ok := m.Get(num); ok && f.Type == Varint {
		return f.Uint
	}
	return 0
}

// Int32 is an int32 field: the low 32 bits of its varint, as protobuf reads it.
func (m Message) Int32(num int) int32 { return int32(m.Uint(num)) }

// Bool is a bool field.
func (m Message) Bool(num int) bool { return m.Uint(num) != 0 }

// Bytes is length-delimited field num (nil when it isn't there).
func (m Message) Bytes(num int) []byte {
	if f, ok := m.Get(num); ok && f.Type == Bytes {
		return f.Raw
	}
	return nil
}

// String is a string field.
func (m Message) String(num int) string { return string(m.Bytes(num)) }

// Message is message field num, parsed; ok is false when it isn't there.
func (m Message) Message(num int) (sub Message, ok bool, err error) {
	f, ok := m.Get(num)
	if !ok || f.Type != Bytes {
		return nil, false, nil
	}
	sub, err = Parse(f.Raw)
	return sub, true, err
}

// ---------- framing ----------

// AppendFrame appends msg as it goes on a stream: its length (a varint), then it.
func AppendFrame(b, msg []byte) []byte {
	b = binary.AppendUvarint(b, uint64(len(msg)))
	return append(b, msg...)
}

// ErrTooLong is a frame whose length is over the reader's limit.
var ErrTooLong = errors.New("protobuf frame too long")

// ReadFrame reads one message from a stream: a varint length, then that many bytes. A
// length over max is ErrTooLong (nothing more is read: a stream can't be resynchronized
// after a bad length); max must not be negative. A stream that ends between frames is
// io.EOF; one that ends inside a frame (its length included) is io.ErrUnexpectedEOF. The
// bytes are read as they come, not into a buffer of the length the frame claims.
func ReadFrame(r *bufio.Reader, max int) ([]byte, error) {
	if max < 0 {
		return nil, fmt.Errorf("pbwire: a negative frame limit (%d)", max)
	}
	l, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, err
	}
	if l > uint64(max) {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLong, l)
	}
	var buf bytes.Buffer
	n, err := buf.ReadFrom(io.LimitReader(r, int64(l)))
	if err != nil {
		return nil, err
	}
	if uint64(n) < l {
		return nil, io.ErrUnexpectedEOF
	}
	return buf.Bytes(), nil
}
