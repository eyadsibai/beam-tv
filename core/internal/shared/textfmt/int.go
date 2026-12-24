package textfmt

import (
	"math/big"
	"strings"
	"unicode"
)

// MaxIntDigits is the most digits int() takes from a str (sys.int_info's default limit).
const MaxIntDigits = 4300

// Int is int(s) for a str: decimal digits of any script, with a sign before them or not,
// a single _ between two of them, and whitespace around it all; false where Python raises
// ValueError. Its whitespace is Go's unicode.IsSpace: str.strip()'s but \x1c-\x1f, which
// int() refuses.
func Int(s string) (*big.Int, bool) {
	s = strings.TrimFunc(s, unicode.IsSpace)
	neg := strings.HasPrefix(s, "-")
	if neg || strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	var digits strings.Builder
	last := '_' // none before the first digit
	for _, r := range s {
		d := DigitValue(r)
		if d < 0 && (r != '_' || last == '_') {
			return nil, false
		}
		if d >= 0 {
			digits.WriteByte(byte('0' + d))
		}
		last = r
	}
	if last == '_' || digits.Len() > MaxIntDigits {
		return nil, false
	}
	n, ok := new(big.Int).SetString(digits.String(), 10)
	if ok && neg {
		n.Neg(n)
	}
	return n, ok
}
