package cli

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// jqDump is v as `jq` prints it: two-space indents, one value or key a line, non-ASCII
// as it is, control characters escaped. beam status --json was made with jq, and its
// readers (the bar, the Mac app, the web remote) get the same bytes from Go. v is made of
// *py.Object, []any, string, py.Number, int, bool and nil.
func jqDump(v any) string {
	var b strings.Builder
	jqValue(&b, v, 0)
	b.WriteByte('\n')
	return b.String()
}

func jqValue(b *strings.Builder, v any, depth int) {
	indent := func(d int) { b.WriteString(strings.Repeat("  ", d)) }
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case int:
		b.WriteString(strconv.Itoa(x))
	case py.Number:
		b.WriteString(string(x))
	case string:
		jqString(b, x)
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, e := range x {
			indent(depth + 1)
			jqValue(b, e, depth+1)
			if i < len(x)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		indent(depth)
		b.WriteByte(']')
	case *py.Object:
		if x == nil || len(x.Keys) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, k := range x.Keys {
			indent(depth + 1)
			jqString(b, k)
			b.WriteString(": ")
			jqValue(b, x.Vals[k], depth+1)
			if i < len(x.Keys)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		indent(depth)
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("jqDump: %T", v))
	}
}

func jqString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
}
