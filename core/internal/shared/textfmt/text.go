// Package textfmt holds Beam's rules for text: what counts as whitespace and as a line break,
// lower case, quoting for messages and for a shell, decoding bytes that aren't UTF-8,
// digits of any script, numbers as a command line takes them, a line from stdin, how an
// OS error and a path are written. Scripts and the bar parse what Beam prints, so these
// rules are fixed: they follow CPython's, as Beam's first versions did, not Go's own.
package textfmt

import (
	"fmt"
	"iter"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// IsSpace is str.isspace for one character: Go's unicode.IsSpace plus the four
// information separators (U+001C to U+001F), which Python counts as whitespace.
func IsSpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f)
}

// Strip is str.strip() with no argument.
func Strip(s string) string {
	return strings.TrimFunc(s, IsSpace)
}

// RStrip is str.rstrip() with no argument.
func RStrip(s string) string {
	return strings.TrimRightFunc(s, IsSpace)
}

// Fields is str.split() with no argument.
func Fields(s string) []string {
	return strings.FieldsFunc(s, IsSpace)
}

// isLineBreak is what str.splitlines splits on (\r\n counts once; see SplitLines).
func isLineBreak(r rune) bool {
	switch r {
	case '\n', '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}

// SplitLines is str.splitlines(): no empty last line for a trailing break.
func SplitLines(s string) []string { return slices.Collect(Lines(s)) }

// Lines is SplitLines one at a time, for a text that may be nothing but line breaks.
func Lines(s string) iter.Seq[string] {
	return func(yield func(string) bool) {
		start := 0
		for i := 0; i < len(s); {
			r, size := utf8.DecodeRuneInString(s[i:])
			if !isLineBreak(r) {
				i += size
				continue
			}
			if !yield(s[start:i]) {
				return
			}
			i += size
			if r == '\r' && i < len(s) && s[i] == '\n' {
				i++
			}
			start = i
		}
		if start < len(s) {
			yield(s[start:])
		}
	}
}

// Lower is str.lower(): Unicode's full lowercase mapping, where it differs from Go's
// simple one only for U+0130 (İ becomes i and a combining dot) and a final sigma.
func Lower(s string) string {
	if isASCII(s) {
		return strings.ToLower(s)
	}
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		switch {
		case r == 0x130:
			b.WriteString("i̇")
		case r == 0x3a3 && finalSigma(rs, i):
			b.WriteRune(0x3c2)
		default:
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// finalSigma: a capital sigma that ends a word (a cased letter before it, none after,
// skipping case-ignorable characters), which Python lowercases to ς.
func finalSigma(rs []rune, i int) bool {
	before := false
	for j := i - 1; j >= 0; j-- {
		if caseIgnorable(rs[j]) {
			continue
		}
		before = cased(rs[j])
		break
	}
	if !before {
		return false
	}
	for j := i + 1; j < len(rs); j++ {
		if caseIgnorable(rs[j]) {
			continue
		}
		return !cased(rs[j])
	}
	return true
}

// cased is Unicode's Cased: Lu, Ll, Lt and Other_Lowercase / Other_Uppercase (ª, º, ...).
func cased(r rune) bool {
	return unicode.IsUpper(r) || unicode.IsLower(r) || unicode.IsTitle(r) ||
		unicode.In(r, unicode.Other_Lowercase, unicode.Other_Uppercase)
}

// caseIgnorable is Unicode's Case_Ignorable: Mn, Me, Cf, Lm, Sk, and Word_Break's
// MidLetter, MidNumLet and Single_Quote.
func caseIgnorable(r rune) bool {
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk) {
		return true
	}
	switch r {
	case '\'', '.', ':', 0xb7, 0x387, 0x55f, 0x5f4, 0x2018, 0x2019, 0x2024, 0xfe13, 0xfe52, 0xfe55, 0xff07, 0xff0e, 0xff1a:
		return true
	}
	return false
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// Repr is repr() of a str. Bytes that aren't UTF-8 show as the surrogates Python's
// surrogateescape decoding gives them (\udc80 to \udcff), as in sys.argv.
func Repr(s string) string {
	quote := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, "\"") {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte(quote)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&b, "\\udc%02x", s[i])
			i++
			continue
		}
		i += size
		switch {
		case r == rune(quote) || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < ' ' || r == 0x7f:
			fmt.Fprintf(&b, "\\x%02x", r)
		case r < 0x7f || unicode.IsPrint(r):
			b.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(&b, "\\x%02x", r)
		case r <= 0xffff:
			fmt.Fprintf(&b, "\\u%04x", r)
		default:
			fmt.Fprintf(&b, "\\U%08x", r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}

// ShellQuote is shlex.quote.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_@%+=:,./-", c) >= 0) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// DecodeIgnore is bytes.decode(errors="ignore"): the text with every byte that isn't
// part of valid UTF-8 dropped.
func DecodeIgnore(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if !(r == utf8.RuneError && size == 1) {
			out.Write(b[:size])
		}
		b = b[size:]
	}
	return out.String()
}

// Head is s[:n] for a str: the first n characters.
func Head(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// DigitValue is the value of a decimal digit (Unicode category Nd, which Python's \d,
// str.isdigit and int() accept), or -1.
func DigitValue(r rune) int {
	if r >= '0' && r <= '9' {
		return int(r - '0')
	}
	if r < 0x80 || !unicode.Is(unicode.Nd, r) {
		return -1
	}
	// Nd comes in runs of ten, 0 to 9; the table's ranges start at a zero.
	for _, rg := range unicode.Nd.R16 {
		if r >= rune(rg.Lo) && r <= rune(rg.Hi) {
			return int(r-rune(rg.Lo)) % 10
		}
	}
	for _, rg := range unicode.Nd.R32 {
		if r >= rune(rg.Lo) && r <= rune(rg.Hi) {
			return int(r-rune(rg.Lo)) % 10
		}
	}
	return -1
}

// IsDigits: one or more decimal digits and nothing else (re's \d+ in full).
func IsDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if DigitValue(r) < 0 {
			return false
		}
	}
	return true
}

// ASCIIDigits turns every decimal digit in s into its ASCII one.
func ASCIIDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if v := DigitValue(r); v >= 0 {
			return rune('0' + v)
		}
		return r
	}, s)
}

// IsWordChar is re's \w for str patterns: a letter, a number or _.
func IsWordChar(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}

// DecodeReplace is bytes.decode(errors="replace"): what isn't UTF-8 is U+FFFD, one for
// each byte that can't start a character, or for the start of one that's cut short (the
// longest part of it that's right so far), as Python replaces it.
func DecodeReplace(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			n = cutShort(b)
		}
		out.WriteRune(r)
		b = b[n:]
	}
	return out.String()
}

// cutShort is how many bytes of b, which don't make a character, start one: 1 for a byte
// that can't, more for a start whose next bytes are right as far as they go.
func cutShort(b []byte) int {
	need, lo, hi := 0, byte(0x80), byte(0xBF) // the character's length, the second byte's range
	switch c := b[0]; {
	case c >= 0xC2 && c <= 0xDF:
		need = 2
	case c == 0xE0:
		need, lo = 3, 0xA0
	case c == 0xED:
		need, hi = 3, 0x9F
	case c >= 0xE1 && c <= 0xEF:
		need = 3
	case c == 0xF0:
		need, lo = 4, 0x90
	case c == 0xF4:
		need, hi = 4, 0x8F
	case c >= 0xF1 && c <= 0xF3:
		need = 4
	default:
		return 1
	}
	n := 1
	if n < len(b) && b[n] >= lo && b[n] <= hi {
		n++
		for n < need && n < len(b) && b[n] >= 0x80 && b[n] <= 0xBF {
			n++
		}
	}
	return n
}

// Printable is text on one line, without control characters (a terminal's escapes among them): for
// what a device sent, or an error quoting it, on its way to the terminal.
func Printable(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		was := space
		if space = IsSpace(r); space {
			r = ' '
		}
		if space && was || !unicode.IsPrint(r) {
			continue
		}
		b.WriteRune(r)
	}
	return Strip(b.String())
}
