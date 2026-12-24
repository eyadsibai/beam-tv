package lg

import (
	"math"
	"strconv"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// pyInt is int(s) for a pipe argument: an optional sign and digits (Unicode ones too),
// spaces around, underscores between digits, within the range of a Go int.
func pyInt(s string) (int, bool) {
	t := py.Strip(s)
	neg := false
	if t != "" && (t[0] == '+' || t[0] == '-') {
		neg, t = t[0] == '-', t[1:]
	}
	if t == "" || strings.HasPrefix(t, "_") || strings.HasSuffix(t, "_") || strings.Contains(t, "__") {
		return 0, false
	}
	limit := uint(math.MaxInt)
	if neg {
		limit++ // the smallest negative int has one more unit of magnitude
	}
	var n uint
	for _, r := range t {
		if r == '_' {
			continue
		}
		d := py.DigitValue(r)
		if d < 0 || n > (limit-uint(d))/10 {
			return 0, false
		}
		n = n*10 + uint(d)
	}
	if neg {
		if n == limit {
			return math.MinInt, true
		}
		return -int(n), true
	}
	return int(n), true
}

// Deleting on a letter grid sends one key press per character. Bound both a
// single deletion and the total in a gathered batch, well above a search box's
// usual text (the grid's clear fallback presses backspace 30 times). Negative
// counts have no deletion meaning; the remote only sends nonnegative lengths.
const maxPipeDeletes = 1024

func pipeDeleteCount(s string) (int, bool) {
	if s == "" {
		return 1, true
	}
	n, ok := pyInt(s)
	return n, ok && n >= 0 && n <= maxPipeDeletes
}

// pyIntOfFloat is int(float(s)).
func pyIntOfFloat(s string) (int, bool) {
	f, ok := pyFloat(s)
	if !ok || math.IsNaN(f) || math.Abs(f) >= math.Ldexp(1, strconv.IntSize-1) {
		return 0, false
	}
	return int(f), true
}
