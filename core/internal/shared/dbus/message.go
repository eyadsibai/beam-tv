package dbus

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// A message's type.
const (
	TypeCall   = 1
	TypeReturn = 2
	TypeError  = 3
	TypeSignal = 4
)

// A message's flags.
const (
	FlagNoReply     = 0x1
	FlagNoAutoStart = 0x2
)

// Message is a D-Bus message: a call, a return, an error or a signal.
type Message struct {
	Type        byte
	Flags       byte
	Serial      uint32
	Path        ObjectPath
	Interface   string
	Member      string
	ErrorName   string
	ReplySerial uint32
	Destination string
	Sender      string
	Signature   Signature
	Body        []any
}

// header fields, by code
const (
	fieldPath        = 1
	fieldInterface   = 2
	fieldMember      = 3
	fieldErrorName   = 4
	fieldReplySerial = 5
	fieldDestination = 6
	fieldSender      = 7
	fieldSignature   = 8
	fieldUnixFDs     = 9
)

// marshal is the message on the wire, little-endian.
func (m *Message) marshal() ([]byte, error) {
	types, err := m.Signature.Types()
	if err != nil {
		return nil, err
	}
	if len(types) != len(m.Body) {
		return nil, fmt.Errorf("dbus: %d values for the signature %q", len(m.Body), m.Signature)
	}
	body := &encoder{}
	for i, t := range types {
		if err := body.value(t, m.Body[i]); err != nil {
			return nil, err
		}
	}
	var fields []any
	add := func(code byte, sig Signature, v any) { fields = append(fields, []any{code, Variant{sig, v}}) }
	if m.Path != "" {
		add(fieldPath, "o", m.Path)
	}
	if m.Interface != "" {
		add(fieldInterface, "s", m.Interface)
	}
	if m.Member != "" {
		add(fieldMember, "s", m.Member)
	}
	if m.ErrorName != "" {
		add(fieldErrorName, "s", m.ErrorName)
	}
	if m.ReplySerial != 0 {
		add(fieldReplySerial, "u", m.ReplySerial)
	}
	if m.Destination != "" {
		add(fieldDestination, "s", m.Destination)
	}
	if m.Sender != "" {
		add(fieldSender, "s", m.Sender)
	}
	if m.Signature != "" {
		add(fieldSignature, "g", m.Signature)
	}
	e := &encoder{b: []byte{'l', m.Type, m.Flags, 1, 0, 0, 0, 0}}
	e.b = binary.LittleEndian.AppendUint32(e.b, m.Serial)
	if err := e.value("a(yv)", fields); err != nil {
		return nil, err
	}
	e.align(8)
	binary.LittleEndian.PutUint32(e.b[4:], uint32(len(body.b)))
	out := append(e.b, body.b...)
	if len(out) > maxMessage {
		return nil, errors.New("dbus: a message over 128 MiB")
	}
	return out, nil
}

// readMessage reads one message.
func readMessage(r io.Reader) (*Message, error) {
	m, _, err := readSized(r)
	return m, err
}

// readSized reads one message, and says how many bytes it was.
func readSized(r io.Reader) (*Message, int, error) {
	head := make([]byte, 16)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, 0, err
	}
	var order binary.ByteOrder
	switch head[0] {
	case 'l':
		order = binary.LittleEndian
	case 'B':
		order = binary.BigEndian
	default:
		return nil, 0, fmt.Errorf("dbus: a message in no byte order (%q)", head[0])
	}
	if head[3] != 1 {
		return nil, 0, fmt.Errorf("dbus: a message of protocol version %d", head[3])
	}
	bodyLen, serial, fieldsLen := order.Uint32(head[4:]), order.Uint32(head[8:]), order.Uint32(head[12:])
	headLen := 16 + int(fieldsLen)
	headLen += (8 - headLen%8) % 8
	if int64(headLen)+int64(bodyLen) > maxMessage {
		return nil, 0, errors.New("dbus: a message over 128 MiB")
	}
	b := make([]byte, headLen+int(bodyLen))
	copy(b, head)
	if _, err := io.ReadFull(r, b[16:]); err != nil {
		return nil, 0, err
	}
	m := &Message{Type: b[1], Flags: b[2], Serial: serial}
	d := &decoder{b: b[:headLen], pos: 12, order: order}
	f, err := d.value("a(yv)")
	if err != nil {
		return nil, 0, err
	}
	for _, pad := range b[d.pos:headLen] {
		if pad != 0 {
			return nil, 0, errors.New("dbus: padding that isn't zero, after the header's fields")
		}
	}
	for _, field := range f.([]any) {
		pair := field.([]any)
		v := pair[1].(Variant)
		ok := true
		switch pair[0].(byte) {
		case fieldPath:
			m.Path, ok = v.Value.(ObjectPath)
		case fieldInterface:
			m.Interface, ok = v.Value.(string)
		case fieldMember:
			m.Member, ok = v.Value.(string)
		case fieldErrorName:
			m.ErrorName, ok = v.Value.(string)
		case fieldReplySerial:
			m.ReplySerial, ok = v.Value.(uint32)
			ok = ok && v.Sig == "u" // (an h is a uint32 too)
		case fieldDestination:
			m.Destination, ok = v.Value.(string)
		case fieldSender:
			m.Sender, ok = v.Value.(string)
		case fieldSignature:
			m.Signature, ok = v.Value.(Signature)
		case fieldUnixFDs:
			var n uint32
			n, ok = v.Value.(uint32)
			if ok = ok && v.Sig == "u"; ok && n > 0 {
				return nil, 0, errors.New("dbus: a message with file descriptors, which weren't asked for")
			}
		}
		if !ok {
			return nil, 0, fmt.Errorf("dbus: header field %d of type %q", pair[0], v.Sig)
		}
	}
	types, err := m.Signature.Types()
	if err != nil {
		return nil, 0, err
	}
	body := &decoder{b: b[headLen:], order: order}
	for _, t := range types {
		v, err := body.value(t)
		if err != nil {
			return nil, 0, err
		}
		m.Body = append(m.Body, v)
	}
	if body.pos != len(body.b) {
		return nil, 0, errors.New("dbus: a body longer than its signature")
	}
	return m, len(b), nil
}

// Error is an error reply.
type Error struct {
	Name    string
	Message string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return e.Name
	}
	return e.Name + ": " + e.Message
}

// asError is an error reply as an *Error.
func asError(m *Message) *Error {
	e := &Error{Name: m.ErrorName}
	if len(m.Body) > 0 {
		e.Message, _ = m.Body[0].(string)
	}
	return e
}
