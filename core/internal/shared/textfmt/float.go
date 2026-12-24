package textfmt

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

// ParseFloat is float(s) for a command-line argument: white space around it (unicode.IsSpace,
// as Python's float() strips — not \x1c-\x1f, which str.strip() strips and float() refuses),
// any script's decimal digits (٠.٣ is 0.3), digits grouped with _, inf. NaN, signed or not,
// comes back as -Inf (as max(0.3, nan) is 0.3); false for what float() refuses.
func ParseFloat(s string) (float64, bool) {
	t := ASCIIDigits(strings.TrimSpace(s))
	if t == "" || strings.ContainsAny(t, "xXpP") {
		return 0, false
	}
	switch strings.ToLower(strings.TrimLeft(t, "+-")) {
	case "nan":
		if len(t) <= 4 { // one sign at most
			return math.Inf(-1), true
		}
	}
	if strings.Contains(t, "_") { // only between two digits, and dropped
		for i := 0; i < len(t); i++ {
			if t[i] == '_' && (i == 0 || i == len(t)-1 || !isASCIIDigit(t[i-1]) || !isASCIIDigit(t[i+1])) {
				return 0, false
			}
		}
		t = strings.ReplaceAll(t, "_", "")
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		var ne *strconv.NumError
		if !errors.As(err, &ne) || ne.Err != strconv.ErrRange {
			return 0, false
		}
	}
	if math.IsNaN(f) {
		f = math.Inf(-1)
	}
	return f, true
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }
