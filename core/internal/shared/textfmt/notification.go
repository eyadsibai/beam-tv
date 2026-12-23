package textfmt

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// NotificationMaxRunes is Beam's conservative single-line notification limit.
const NotificationMaxRunes = 160

// IsNotificationLine allows a nonblank UTF-8 line with ordinary Unicode
// spaces, joiners and direction marks. Control characters, line separators
// and bidi embeddings, overrides and isolates do not belong in a notification.
func IsNotificationLine(text string) bool {
	return utf8.ValidString(text) && strings.TrimSpace(text) != "" && !strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) ||
			r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069'
	})
}
