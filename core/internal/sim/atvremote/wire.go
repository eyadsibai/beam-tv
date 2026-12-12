package atvremote

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// The protobuf wire format, as much of it as the simulator speaks: varints and
// length-delimited fields. It is the simulator's own, kept apart from the driver's codec
// (core/internal/shared/pbwire, Go core phase 5 part 2) on purpose, so a mistake in one
// can't hide the same mistake in the other; the golden bytes in
// tests/fixtures/atvremote, made with androidtvremote2's own protobuf classes, check both.

const (
	wireVarint = 0
	wireBytes  = 2
)

// enc builds one message.
type enc []byte

func (e enc) tag(num, wire int) enc {
	return binary.AppendUvarint(e, uint64(num)<<3|uint64(wire))
}

// varint adds a varint field; a zero is left out, as proto3 does.
func (e enc) varint(num int, v uint64) enc {
	if v == 0 {
		return e
	}
	return binary.AppendUvarint(e.tag(num, wireVarint), v)
}

// varint2 adds a varint field even when it is zero (a proto2 required field).
func (e enc) varint2(num int, v uint64) enc {
	return binary.AppendUvarint(e.tag(num, wireVarint), v)
}

func (e enc) boolean(num int, v bool) enc {
	if !v {
		return e
	}
	return e.varint(num, 1)
}

// bytes adds a length-delimited field (a string, bytes, or a message), even an empty one:
// an empty sub-message still says which kind of message this is.
func (e enc) bytes(num int, b []byte) enc {
	e = binary.AppendUvarint(e.tag(num, wireBytes), uint64(len(b)))
	return append(e, b...)
}

// str adds a string field; an empty one is left out, as proto3 does.
func (e enc) str(num int, s string) enc {
	if s == "" {
		return e
	}
	return e.bytes(num, []byte(s))
}

// field is one field of a parsed message.
type field struct {
	num  int
	wire int
	v    uint64 // a varint's value
	b    []byte // a length-delimited field's bytes
}

// fields is a parsed message: its fields in order.
type fields []field

var errMalformed = errors.New("malformed protobuf")

func parse(b []byte) (fields, error) {
	var out fields
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return nil, errMalformed
		}
		b = b[n:]
		f := field{num: int(key >> 3), wire: int(key & 7)}
		switch f.wire {
		case wireVarint:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return nil, errMalformed
			}
			f.v, b = v, b[n:]
		case wireBytes:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return nil, errMalformed
			}
			f.b, b = b[n:n+int(l)], b[n+int(l):]
		case 1: // fixed64
			if len(b) < 8 {
				return nil, errMalformed
			}
			b = b[8:]
		case 5: // fixed32
			if len(b) < 4 {
				return nil, errMalformed
			}
			b = b[4:]
		default:
			return nil, fmt.Errorf("%w: wire type %d", errMalformed, f.wire)
		}
		out = append(out, f)
	}
	return out, nil
}

// get is the last field numbered num (protobuf's rule for a repeated singular field).
func (fs fields) get(num int) (field, bool) {
	for i := len(fs) - 1; i >= 0; i-- {
		if fs[i].num == num {
			return fs[i], true
		}
	}
	return field{}, false
}

func (fs fields) has(num int) bool {
	_, ok := fs.get(num)
	return ok
}

func (fs fields) uint(num int) uint64 {
	f, _ := fs.get(num)
	return f.v
}

func (fs fields) str(num int) string {
	f, _ := fs.get(num)
	return string(f.b)
}

// msg is the sub-message numbered num, parsed (nil, false when it isn't there or doesn't parse).
func (fs fields) msg(num int) (fields, bool) {
	f, ok := fs.get(num)
	if !ok || f.wire != wireBytes {
		return nil, false
	}
	m, err := parse(f.b)
	return m, err == nil
}

// all is every field numbered num, for a repeated field.
func (fs fields) all(num int) []field {
	var out []field
	for _, f := range fs {
		if f.num == num {
			out = append(out, f)
		}
	}
	return out
}

// maxMessage is the most a message may be: the remote's are a few hundred bytes.
const maxMessage = 1 << 20

// writeFrame sends one message: its length as a varint, then the message.
func writeFrame(w io.Writer, msg []byte) error {
	_, err := w.Write(append(binary.AppendUvarint(nil, uint64(len(msg))), msg...))
	return err
}

// readFrame reads one message.
func readFrame(r *bufio.Reader) ([]byte, error) {
	l, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, err
	}
	if l > maxMessage {
		return nil, fmt.Errorf("a message of %d bytes", l)
	}
	b := make([]byte, l)
	_, err = io.ReadFull(r, b)
	return b, err
}
