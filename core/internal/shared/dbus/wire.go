package dbus

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

// ObjectPath is a value of D-Bus type o, Signature one of type g.
type (
	ObjectPath string
	Signature  string
)

// Variant is a value of D-Bus type v: a value with its type.
type Variant struct {
	Sig   Signature
	Value any
}

// What a decoded value is in Go, by its D-Bus type:
//
//	y byte   b bool     n int16   q uint16   i int32   u uint32   x int64   t uint64
//	d float64   s string   o ObjectPath   g Signature   v Variant   h uint32 (an index)
//	ay []byte   a{..} map[any]any   other arrays []any   (..) []any
//
// Encoding takes those, and also any Go slice, array or map whose elements fit, and any
// integer kind for an integer type (checked to fit).

const maxMessage = 128 << 20 // the spec's limit on a message (and on an array 64 MiB)

// errType is a value that doesn't fit its signature.
type errType struct {
	sig string
	v   any
}

func (e errType) Error() string { return fmt.Sprintf("dbus: %T doesn't fit the type %q", e.v, e.sig) }

// The spec's limits on a signature: 255 bytes, and 32 arrays and 32 structs nested.
const (
	maxSignature = 255
	maxNesting   = 32
)

// nextType is the length of the first complete type in sig, 0 if sig starts with none.
func nextType(sig string) int { return nextTypeIn(sig, 0, 0) }

// nextTypeIn is nextType inside arrays arrays and structs structs; 0 past the limits.
func nextTypeIn(sig string, arrays, structs int) int {
	if sig == "" {
		return 0
	}
	switch sig[0] {
	case 'y', 'b', 'n', 'q', 'i', 'u', 'x', 't', 'd', 's', 'o', 'g', 'v', 'h':
		return 1
	case 'a':
		if arrays++; arrays > maxNesting {
			return 0
		}
		if len(sig) > 1 && sig[1] == '{' { // (a dict entry is within its array's count)
			k := nextTypeIn(sig[2:], arrays, structs)
			if k != 1 || !basic(sig[2]) {
				return 0
			}
			v := nextTypeIn(sig[3:], arrays, structs)
			if v == 0 || len(sig) <= 3+v || sig[3+v] != '}' {
				return 0
			}
			return 4 + v
		}
		n := nextTypeIn(sig[1:], arrays, structs)
		if n == 0 {
			return 0
		}
		return 1 + n
	case '(':
		if structs++; structs > maxNesting {
			return 0
		}
		i := 1
		for i < len(sig) && sig[i] != ')' {
			n := nextTypeIn(sig[i:], arrays, structs)
			if n == 0 {
				return 0
			}
			i += n
		}
		if i == 1 || i >= len(sig) {
			return 0
		}
		return i + 1
	}
	return 0
}

func basic(c byte) bool { return strings.IndexByte("ybnqiuxtdsogh", c) >= 0 }

// Types splits a signature into its complete types; an error if it isn't one.
func (s Signature) Types() ([]string, error) {
	if len(s) > maxSignature {
		return nil, fmt.Errorf("dbus: signature %q is too long", s)
	}
	var out []string
	for rest := string(s); rest != ""; {
		n := nextType(rest)
		if n == 0 {
			return nil, fmt.Errorf("dbus: bad signature %q", s)
		}
		out = append(out, rest[:n])
		rest = rest[n:]
	}
	return out, nil
}

func alignOf(c byte) int {
	switch c {
	case 'y', 'g', 'v':
		return 1
	case 'n', 'q':
		return 2
	case 'x', 't', 'd', '(', '{':
		return 8
	}
	return 4
}

// ---------- encoding ----------

type encoder struct {
	b     []byte
	depth int // containers around this value
}

// maxDepth is the most containers (arrays, structs and variants) a value may be in: a
// signature's 32 arrays and 32 structs; a variant counts toward it too, so a value nested
// through variants ends there as well (and a Go value that contains itself, going out).
const maxDepth = 2 * maxNesting

var errDeep = errors.New("dbus: a value nested more than 64 deep")

// container counts a value of type c on the way in, if it's a container; out undoes it.
func container(c byte, depth *int) (out func(), err error) {
	if c != 'a' && c != '(' && c != 'v' {
		return func() {}, nil
	}
	if *depth++; *depth > maxDepth {
		*depth--
		return nil, errDeep
	}
	return func() { *depth-- }, nil
}

func (e *encoder) align(n int) {
	for len(e.b)%n != 0 {
		e.b = append(e.b, 0)
	}
}

func (e *encoder) u32(v uint32) {
	e.align(4)
	e.b = binary.LittleEndian.AppendUint32(e.b, v)
}

func (e *encoder) str(s string) {
	e.u32(uint32(len(s)))
	e.b = append(append(e.b, s...), 0)
}

// integer is v as an int64 or uint64, if it's an integer of any kind.
func integer(v any) (i int64, u uint64, signed, ok bool) {
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return r.Int(), 0, true, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return 0, r.Uint(), false, true
	}
	return 0, 0, false, false
}

// fits says whether an integer is within [lo, hi].
func fits(v any, lo int64, hi uint64) bool {
	i, u, signed, ok := integer(v)
	if !ok {
		return false
	}
	if signed {
		return i >= lo && (i < 0 || uint64(i) <= hi)
	}
	return u <= hi
}

func asInt(v any) int64 {
	i, u, signed, _ := integer(v)
	if signed {
		return i
	}
	return int64(u)
}

func (e *encoder) value(sig string, v any) error {
	c := sig[0]
	out, err := container(c, &e.depth)
	if err != nil {
		return err
	}
	defer out()
	e.align(alignOf(c))
	switch c {
	case 'y':
		if !fits(v, 0, math.MaxUint8) {
			return errType{sig, v}
		}
		e.b = append(e.b, byte(asInt(v)))
	case 'b':
		b, ok := v.(bool)
		if !ok {
			return errType{sig, v}
		}
		var n uint32
		if b {
			n = 1
		}
		e.u32(n)
	case 'n', 'q':
		lo, hi := int64(math.MinInt16), uint64(math.MaxInt16)
		if c == 'q' {
			lo, hi = 0, math.MaxUint16
		}
		if !fits(v, lo, hi) {
			return errType{sig, v}
		}
		e.b = binary.LittleEndian.AppendUint16(e.b, uint16(asInt(v)))
	case 'i', 'u', 'h':
		lo, hi := int64(math.MinInt32), uint64(math.MaxInt32)
		if c != 'i' {
			lo, hi = 0, math.MaxUint32
		}
		if !fits(v, lo, hi) {
			return errType{sig, v}
		}
		e.b = binary.LittleEndian.AppendUint32(e.b, uint32(asInt(v)))
	case 'x':
		if !fits(v, math.MinInt64, math.MaxInt64) {
			return errType{sig, v}
		}
		e.b = binary.LittleEndian.AppendUint64(e.b, uint64(asInt(v)))
	case 't':
		_, u, signed, ok := integer(v)
		if !ok || signed && asInt(v) < 0 {
			return errType{sig, v}
		}
		if signed {
			u = uint64(asInt(v))
		}
		e.b = binary.LittleEndian.AppendUint64(e.b, u)
	case 'd':
		f, ok := v.(float64)
		if !ok {
			return errType{sig, v}
		}
		e.b = binary.LittleEndian.AppendUint64(e.b, math.Float64bits(f))
	case 's', 'o':
		s, ok := text(v)
		if !ok || !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0 || c == 'o' && !validPath(s) {
			return errType{sig, v}
		}
		e.str(s)
	case 'g':
		s, ok := text(v)
		if _, err := Signature(s).Types(); !ok || err != nil {
			return errType{sig, v}
		}
		e.b = append(append(append(e.b, byte(len(s))), s...), 0)
	case 'v':
		vv, ok := v.(Variant)
		if !ok {
			return errType{sig, v}
		}
		if t, err := vv.Sig.Types(); err != nil || len(t) != 1 {
			return errType{sig, v}
		}
		e.b = append(append(append(e.b, byte(len(vv.Sig))), vv.Sig...), 0)
		return e.value(string(vv.Sig), vv.Value)
	case 'a':
		return e.array(sig, v)
	case '(':
		return e.fields(sig[1:len(sig)-1], v)
	default:
		return errType{sig, v}
	}
	return nil
}

func text(v any) (string, bool) {
	switch s := v.(type) {
	case string:
		return s, true
	case ObjectPath:
		return string(s), true
	case Signature:
		return string(s), true
	}
	return "", false
}

// fields encodes a struct's (or a dict entry's) fields, from a []any.
func (e *encoder) fields(inner string, v any) error {
	r := reflect.ValueOf(v)
	if r.Kind() != reflect.Slice && r.Kind() != reflect.Array {
		return errType{"(" + inner + ")", v}
	}
	types, err := Signature(inner).Types()
	if err != nil || len(types) != r.Len() {
		return errType{"(" + inner + ")", v}
	}
	for i, t := range types {
		if err := e.value(t, r.Index(i).Interface()); err != nil {
			return err
		}
	}
	return nil
}

func (e *encoder) array(sig string, v any) error {
	elem := sig[1:]
	r := reflect.ValueOf(v)
	e.u32(0)
	at := len(e.b) - 4
	e.align(alignOf(elem[0]))
	start := len(e.b)
	switch {
	case elem[0] == '{':
		if r.Kind() != reflect.Map {
			return errType{sig, v}
		}
		// Each key as it goes on the wire (an entry starts at a multiple of 8, so a key is the
		// same bytes on its own): two that are one value there are refused, and the entries go
		// in the keys' order, so the same map is the same message
		type entry struct {
			key []byte
			v   reflect.Value
		}
		kt, vt := elem[1:2], elem[2:len(elem)-1]
		var entries []entry
		seen := map[string]bool{}
		for it := r.MapRange(); it.Next(); {
			k := &encoder{}
			if err := k.value(kt, it.Key().Interface()); err != nil {
				return err
			}
			if seen[string(k.b)] {
				return fmt.Errorf("dbus: two keys of a %q are one value, %v", sig, it.Key().Interface())
			}
			seen[string(k.b)] = true
			entries = append(entries, entry{k.b, it.Value()})
		}
		slices.SortFunc(entries, func(a, b entry) int { return bytes.Compare(a.key, b.key) })
		for _, en := range entries {
			e.align(8)
			e.b = append(e.b, en.key...)
			if err := e.value(vt, en.v.Interface()); err != nil {
				return err
			}
		}
	case r.Kind() == reflect.Slice || r.Kind() == reflect.Array:
		if b, ok := v.([]byte); ok && elem == "y" {
			e.b = append(e.b, b...)
			break
		}
		for i := range r.Len() {
			if err := e.value(elem, r.Index(i).Interface()); err != nil {
				return err
			}
		}
	case v == nil:
	default:
		return errType{sig, v}
	}
	n := len(e.b) - start
	if n > 64<<20 {
		return errors.New("dbus: an array is over 64 MiB")
	}
	binary.LittleEndian.PutUint32(e.b[at:], uint32(n))
	return nil
}

func validPath(p string) bool {
	if p == "/" {
		return true
	}
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return false
	}
	for _, part := range strings.Split(p[1:], "/") {
		if part == "" {
			return false
		}
		for _, c := range part {
			if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
				return false
			}
		}
	}
	return true
}

// ---------- decoding ----------

type decoder struct {
	b     []byte
	pos   int
	depth int              // containers around this value
	order binary.ByteOrder // nil: little-endian
}

func (d *decoder) byteOrder() binary.ByteOrder {
	if d.order == nil {
		return binary.LittleEndian
	}
	return d.order
}

var errShort = errors.New("dbus: a message ended too soon")

func (d *decoder) align(n int) error {
	for d.pos%n != 0 {
		if d.pos >= len(d.b) {
			return errShort
		}
		if d.b[d.pos] != 0 {
			return errors.New("dbus: padding that isn't zero")
		}
		d.pos++
	}
	return nil
}

func (d *decoder) take(n int) ([]byte, error) {
	if n < 0 || d.pos+n > len(d.b) {
		return nil, errShort
	}
	b := d.b[d.pos : d.pos+n]
	d.pos += n
	return b, nil
}

func (d *decoder) u32() (uint32, error) {
	if err := d.align(4); err != nil {
		return 0, err
	}
	b, err := d.take(4)
	if err != nil {
		return 0, err
	}
	return d.byteOrder().Uint32(b), nil
}

func (d *decoder) str() (string, error) {
	n, err := d.u32()
	if err != nil {
		return "", err
	}
	b, err := d.take(int(n) + 1)
	if err != nil {
		return "", err
	}
	if b[n] != 0 || !utf8.Valid(b[:n]) || slices.Contains(b[:n], 0) {
		return "", errors.New("dbus: a string that isn't one")
	}
	return string(b[:n]), nil
}

// sig is a signature (g, or a variant's type): its length, it, and a NUL; one that's valid.
func (d *decoder) sig() (string, error) {
	b, err := d.take(1)
	if err != nil {
		return "", err
	}
	s, err := d.take(int(b[0]) + 1)
	if err != nil {
		return "", err
	}
	sig := string(s[:b[0]])
	if s[b[0]] != 0 {
		return "", fmt.Errorf("dbus: the signature %q has no NUL after it", sig)
	}
	if _, err := Signature(sig).Types(); err != nil {
		return "", err
	}
	return sig, nil
}

func (d *decoder) value(sig string) (any, error) {
	c := sig[0]
	out, err := container(c, &d.depth)
	if err != nil {
		return nil, err
	}
	defer out()
	if err := d.align(alignOf(c)); err != nil {
		return nil, err
	}
	switch c {
	case 'y':
		b, err := d.take(1)
		if err != nil {
			return nil, err
		}
		return b[0], nil
	case 'b':
		n, err := d.u32()
		if err != nil {
			return nil, err
		}
		if n > 1 {
			return nil, errors.New("dbus: a boolean that's neither 0 nor 1")
		}
		return n == 1, nil
	case 'n', 'q':
		b, err := d.take(2)
		if err != nil {
			return nil, err
		}
		n := d.byteOrder().Uint16(b)
		if c == 'n' {
			return int16(n), nil
		}
		return n, nil
	case 'i':
		n, err := d.u32()
		return int32(n), err
	case 'u', 'h':
		return d.u32()
	case 'x', 't', 'd':
		b, err := d.take(8)
		if err != nil {
			return nil, err
		}
		n := d.byteOrder().Uint64(b)
		switch c {
		case 'x':
			return int64(n), nil
		case 'd':
			return math.Float64frombits(n), nil
		}
		return n, nil
	case 's':
		return d.str()
	case 'o':
		s, err := d.str()
		if err == nil && !validPath(s) {
			err = fmt.Errorf("dbus: %q isn't an object path", s)
		}
		return ObjectPath(s), err
	case 'g':
		s, err := d.sig()
		return Signature(s), err
	case 'v':
		s, err := d.sig()
		if err != nil {
			return nil, err
		}
		if t, err := Signature(s).Types(); err != nil || len(t) != 1 {
			return nil, fmt.Errorf("dbus: a variant of type %q", s)
		}
		v, err := d.value(s)
		return Variant{Signature(s), v}, err
	case 'a':
		return d.array(sig[1:])
	case '(':
		types, err := Signature(sig[1 : len(sig)-1]).Types()
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(types))
		for _, t := range types {
			v, err := d.value(t)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	return nil, fmt.Errorf("dbus: no type %q", c)
}

func (d *decoder) array(elem string) (any, error) {
	n, err := d.u32()
	if err != nil {
		return nil, err
	}
	if n > 64<<20 {
		return nil, errors.New("dbus: an array is over 64 MiB")
	}
	if err := d.align(alignOf(elem[0])); err != nil {
		return nil, err
	}
	end := d.pos + int(n)
	if end > len(d.b) {
		return nil, errShort
	}
	if elem == "y" {
		b, _ := d.take(int(n))
		return slices.Clone(b), nil
	}
	if elem[0] == '{' {
		m := map[any]any{}
		for d.pos < end {
			if err := d.align(8); err != nil {
				return nil, err
			}
			k, err := d.value(elem[1:2])
			if err != nil {
				return nil, err
			}
			v, err := d.value(elem[2 : len(elem)-1])
			if err != nil {
				return nil, err
			}
			m[k] = v
		}
		if d.pos != end {
			return nil, errors.New("dbus: an array's length is wrong")
		}
		return m, nil
	}
	out := []any{}
	for d.pos < end {
		v, err := d.value(elem)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if d.pos != end {
		return nil, errors.New("dbus: an array's length is wrong")
	}
	return out, nil
}
