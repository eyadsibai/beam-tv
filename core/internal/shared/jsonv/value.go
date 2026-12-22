// Package jsonv is the JSON value model Beam reads and prints: Load gives nil, bool,
// Number, string, []any and *Object, an object that keeps its keys in order. Repr, Str and
// Dumps print a value, and Truthy tests it, by fixed rules (CPython's, which Beam's first
// versions used), so that what Beam prints keeps the same bytes.
package jsonv

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
)

// JSON as Python's json module reads it: Load gives nil, bool, Number, string, []any and
// *Object, an object that keeps its keys in order as a dict does. The helpers below print
// such a value as Python's str(), repr() and json.dumps() would, and test it as Python's
// truthiness does.

// Number is a JSON number as written; Python reads it as an int, or a float when it has a
// fraction or an exponent.
type Number string

// IsFloat says whether Python reads n as a float.
func (n Number) IsFloat() bool { return strings.ContainsAny(string(n), ".eE") }

// Float is n's value.
func (n Number) Float() float64 {
	f, _ := strconv.ParseFloat(string(n), 64)
	return f
}

// String is str(n): an int as written (but -0 is 0), a float as repr() shows it.
func (n Number) String() string {
	if n.IsFloat() {
		return FloatRepr(n.Float())
	}
	s := strings.TrimLeft(string(n), "-")
	if strings.Trim(s, "0") == "" {
		return "0"
	}
	return string(n)
}

// Object is a JSON object, its keys in the order they came (a later duplicate replaces
// the value but keeps the first one's place, as in a dict).
type Object struct {
	Keys []string
	Vals map[string]any
}

// NewObject is an empty Object.
func NewObject() *Object { return &Object{Vals: map[string]any{}} }

// Set adds or replaces key.
func (o *Object) Set(key string, v any) *Object {
	if _, ok := o.Vals[key]; !ok {
		o.Keys = append(o.Keys, key)
	}
	o.Vals[key] = v
	return o
}

// Has says whether key is there.
func (o *Object) Has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.Vals[key]
	return ok
}

// Get is o.get(key): nil when it isn't there (or o is nil).
func (o *Object) Get(key string) any {
	if o == nil {
		return nil
	}
	return o.Vals[key]
}

// Load parses one JSON value, as json.loads does: anything after it is an error.
func Load(data []byte) (any, error) {
	if tooDeep(data) {
		return nil, errors.New("nested too deep")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := loadValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("Extra data")
	}
	return v, nil
}

// LoadText is Load for what may hold files' names. One that isn't UTF-8 is a str with a surrogate
// for each odd byte (Python's surrogateescape), which json.dumps and DumpsString write as \udc80
// to \udcff: on its own, as no text of anyone's has it. Here it's that byte again. Load reads each
// as U+FFFD, as encoding/json does.
func LoadText(data []byte) (any, error) {
	v, err := Load(data)
	if err != nil || !bytes.Contains(bytes.ToLower(data), []byte(`\udc`)) {
		return v, err
	}
	// They go through encoding/json as characters of the last private-use plane: 256 in a row that
	// the text itself has none of
	stand, has := rune(0x10FE00), Dumps(v, false)
	for strings.ContainsFunc(has, func(r rune) bool { return r&^0xFF == stand }) {
		if stand -= 0x100; stand < 0x100000 {
			return v, nil // a text with some of them all
		}
	}
	var out []byte
	high := false // the escape before this one was the first half of a pair
	for i := 0; i < len(data); {
		if data[i] != '\\' {
			out, high = append(out, data[i]), false
			i++
			continue
		}
		n, r := 2, uint64(0)
		if data[i+1] == 'u' {
			n = 6
			r, _ = strconv.ParseUint(string(data[i+2:i+6]), 16, 16)
		}
		if !high && r >= 0xDC80 && r <= 0xDCFF {
			out = utf8.AppendRune(out, stand+rune(r-0xDC00))
		} else {
			out = append(out, data[i:i+n]...)
		}
		high = r >= 0xD800 && r <= 0xDBFF
		i += n
	}
	if v, err = Load(out); err != nil {
		return nil, err
	}
	return withBytes(v, stand), nil
}

func withBytes(v any, stand rune) any {
	switch t := v.(type) {
	case string:
		var b []byte
		for _, r := range t {
			if r&^0xFF == stand {
				b = append(b, byte(r))
			} else {
				b = utf8.AppendRune(b, r)
			}
		}
		return string(b)
	case []any:
		for i, x := range t {
			t[i] = withBytes(x, stand)
		}
	case *Object:
		out := NewObject()
		for _, k := range t.Keys {
			out.Set(withBytes(k, stand).(string), withBytes(t.Vals[k], stand))
		}
		return out
	}
	return v
}

func loadValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := NewObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := loadValue(dec)
				if err != nil {
					return nil, err
				}
				o.Set(kt.(string), v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return o, nil
		case '[':
			l := []any{}
			for dec.More() {
				v, err := loadValue(dec)
				if err != nil {
					return nil, err
				}
				l = append(l, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return l, nil
		}
		return nil, fmt.Errorf("unexpected %v", t)
	case json.Number:
		return Number(t), nil
	default:
		return t, nil // nil, bool or string
	}
}

// AsObject is v when it's an object, else nil.
func AsObject(v any) *Object {
	o, _ := v.(*Object)
	return o
}

// Truthy is bool(v).
func Truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case Number:
		return t.Float() != 0
	case string:
		return t != ""
	case []any:
		return len(t) > 0
	case *Object:
		return t != nil && len(t.Keys) > 0
	}
	return true
}

// Str is str(v).
func Str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return Repr(v)
}

// Repr is repr(v).
func Repr(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case bool:
		if t {
			return "True"
		}
		return "False"
	case Number:
		return t.String()
	case string:
		return textfmt.Repr(t)
	case []any:
		parts := make([]string, len(t))
		for i, x := range t {
			parts[i] = Repr(x)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *Object:
		parts := make([]string, 0, len(t.Keys))
		for _, k := range t.Keys {
			parts = append(parts, textfmt.Repr(k)+": "+Repr(t.Vals[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return fmt.Sprint(v)
}

// Dumps is json.dumps(v) with its default separators; asciiOnly is ensure_ascii.
func Dumps(v any, asciiOnly bool) string {
	var b strings.Builder
	dump(&b, v, asciiOnly)
	return b.String()
}

func dump(b *strings.Builder, v any, asciiOnly bool) {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if t {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case int:
		b.WriteString(strconv.Itoa(t))
	case Number:
		if t.IsFloat() {
			f := t.Float()
			switch {
			case math.IsInf(f, 1):
				b.WriteString("Infinity")
			case math.IsInf(f, -1):
				b.WriteString("-Infinity")
			default:
				b.WriteString(FloatRepr(f))
			}
		} else {
			b.WriteString(t.String())
		}
	case string:
		if asciiOnly {
			b.WriteString(DumpsString(t))
		} else {
			b.WriteString(DumpsUnicode(t))
		}
	case []any:
		b.WriteByte('[')
		for i, x := range t {
			if i > 0 {
				b.WriteString(", ")
			}
			dump(b, x, asciiOnly)
		}
		b.WriteByte(']')
	case *Object:
		b.WriteByte('{')
		for i, k := range t.Keys {
			if i > 0 {
				b.WriteString(", ")
			}
			dump(b, k, asciiOnly)
			b.WriteString(": ")
			dump(b, t.Vals[k], asciiOnly)
		}
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("jsonv.Dumps: %T", v))
	}
}

// DumpsUnicode is json.dumps of a str with ensure_ascii=False: only the quote, the
// backslash and control characters are escaped.
func DumpsUnicode(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// FloatRepr is repr() of a float: the shortest digits that read back the same, in fixed
// notation from 1e-4 up to 1e16 (with at least one digit after the point), else as
// d.ddde+XX.
func FloatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	e := strconv.FormatFloat(f, 'e', -1, 64) // -d.ddde±XX
	sign := ""
	if e[0] == '-' {
		sign, e = "-", e[1:]
	}
	mant, expText, _ := strings.Cut(e, "e")
	exp, _ := strconv.Atoi(expText)
	digits := strings.Replace(mant, ".", "", 1)
	if exp < -4 || exp >= 16 {
		m := digits[:1]
		if len(digits) > 1 {
			m += "." + digits[1:]
		}
		es := "+"
		if exp < 0 {
			es, exp = "-", -exp
		}
		return fmt.Sprintf("%s%se%s%02d", sign, m, es, exp)
	}
	var out string
	if exp < 0 {
		out = "0." + strings.Repeat("0", -exp-1) + digits
	} else if len(digits) <= exp+1 {
		out = digits + strings.Repeat("0", exp+1-len(digits)) + ".0"
	} else {
		out = digits[:exp+1] + "." + digits[exp+1:]
	}
	return sign + out
}

// depthMax is how many lists and objects inside each other Load refuses: a server's reply can be
// all brackets. The newest encoding/json stops at 10,001 itself, older ones never.
const depthMax = 10000

func tooDeep(data []byte) bool {
	depth, quoted := 0, false
	for i := 0; i < len(data); i++ {
		switch c := data[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '[' || c == '{':
			if depth++; depth >= depthMax {
				return true
			}
		case c == ']' || c == '}':
			depth--
		}
	}
	return false
}
