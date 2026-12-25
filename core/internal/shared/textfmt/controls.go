package textfmt

import "strings"

// HasControls says whether s has a control character of ASCII: a line break, a tab, an escape. What a client of
// Rimokon types, searches for or casts has none, since a command reads it from its stdin as one line.
func HasControls(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}
