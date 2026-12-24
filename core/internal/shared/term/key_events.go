package term

import (
	"io"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// KeyPhase is reported by the enhanced keyboard protocol. Plain bytes (such
// as paste) are single legacy taps, never evidence of a physical hold.
type KeyPhase int

const (
	KeyPress KeyPhase = iota
	KeyRepeat
	KeyRelease
	KeyFocusLost
	KeyLegacyTap
)

// Key is the remote's usual terminal key spelling. Text contains associated
// text, if the terminal reports it, for the existing typing mode.
type RemoteKeyEvent struct {
	Key, Text string
	Physical  string // stable key identity, independent of modifiers and text
	Phase     KeyPhase
}

// EnableRemoteKeyEvents is used only in an explicitly opted-in terminal that
// supports Kitty's keyboard protocol. Request unambiguous escape encoding,
// press/repeat/release events, all keys as events and associated text. Focus
// reporting supplies the cancel event when the terminal loses focus.
// https://sw.kovidgoyal.net/kitty/keyboard-protocol/
func EnableRemoteKeyEvents(out io.Writer) (func(), error) {
	restore := sync.OnceFunc(func() { _, _ = io.WriteString(out, "\x1b[?1004l\x1b[<u") })
	if _, err := io.WriteString(out, "\x1b[>27u\x1b[?1004h"); err != nil {
		restore()
		return nil, err
	}
	return restore, nil
}

const maxKeyCSI = 256

// RemoteEvent decodes one complete key from ReadKeys. The same reader handles
// split escape sequences, invalid UTF-8 and timestamps for both keyboard modes.
func RemoteEvent(k string) (RemoteKeyEvent, bool) {
	if strings.HasPrefix(k, "\x1b[") && len(k) >= 3 && len(k) <= maxKeyCSI+1 {
		return decodeRemoteEvent(k[2:len(k)-1], k[len(k)-1])
	}
	if k == "\x1b" || utf8.RuneCountInString(k) != 1 {
		return RemoteKeyEvent{}, false
	}
	return RemoteKeyEvent{Key: k, Phase: KeyLegacyTap}, true
}

func decodeRemoteEvent(params string, final byte) (RemoteKeyEvent, bool) {
	if params == "" && final == 'O' {
		return RemoteKeyEvent{Phase: KeyFocusLost}, true
	}
	fields := strings.Split(params, ";")
	if len(fields) > 3 {
		return RemoteKeyEvent{}, false
	}
	mods, phase, ok := keyModifiers(fields)
	if !ok {
		return RemoteKeyEvent{}, false
	}
	// Release identifies the physical key even when a modifier changed
	// meanwhile. Lock bits do not change shortcut selection.
	if phase == KeyRelease {
		mods = 0
	}
	mods &= 63
	if mods&^5 != 0 { // no Alt/Meta/Super shortcuts in the remote
		return RemoteKeyEvent{}, false
	}
	e := RemoteKeyEvent{Phase: phase}
	if final == 'u' {
		code, _, _ := strings.Cut(fields[0], ":")
		n, err := strconv.Atoi(code)
		if err != nil || n < 0 || n > utf8.MaxRune || !utf8.ValidRune(rune(n)) || n >= 57344 && n <= 63743 {
			return RemoteKeyEvent{}, false
		}
		r := rune(n)
		e.Physical = string(r)
		if mods&4 != 0 {
			if r < 'a' || r > 'z' {
				return RemoteKeyEvent{}, false
			}
			r -= 'a' - 1
		} else if mods&1 != 0 && r >= 'a' && r <= 'z' {
			r = unicode.ToUpper(r)
		}
		if !unicode.IsPrint(r) && r != '\r' && r != '\t' && r != 0x7f && r != 0x1b && r != 3 && r != 4 {
			return RemoteKeyEvent{}, false
		}
		e.Key = string(r)
		if phase != KeyRelease && len(fields) == 3 {
			e.Text = associatedText(fields[2])
		}
		// A shifted punctuation key (for example +) is identified by its
		// associated single character. Preserve multi-character composition
		// in Text without losing the key's identity.
		if mods == 1 && utf8.RuneCountInString(e.Text) == 1 {
			e.Key = e.Text
		}
		return e, true
	}
	if strings.ContainsRune("ABCD", rune(final)) && (fields[0] == "" || fields[0] == "1") {
		e.Physical = "\x1b[" + string(final)
		if mods == 0 {
			e.Key = e.Physical
		} else if mods == 1 {
			e.Key = "\x1b[1;2" + string(final) // LG's faster pointer move
		} else {
			return RemoteKeyEvent{}, false
		}
		return e, true
	}
	if final == '~' && mods == 0 && (fields[0] == "5" || fields[0] == "6") {
		e.Key = "\x1b[" + fields[0] + "~" // PageUp/PageDown
		e.Physical = e.Key
		return e, true
	}
	return RemoteKeyEvent{}, false
}

func keyModifiers(fields []string) (int, KeyPhase, bool) {
	if len(fields) == 1 || fields[1] == "" {
		return 0, KeyPress, true
	}
	mod, event, hasEvent := strings.Cut(fields[1], ":")
	m, err := strconv.Atoi(mod)
	if err != nil || m < 1 || m > 256 {
		return 0, KeyPress, false
	}
	if !hasEvent {
		return m - 1, KeyPress, true
	}
	n, err := strconv.Atoi(event)
	if err != nil || n < 1 || n > 3 {
		return 0, KeyPress, false
	}
	return m - 1, KeyPhase(n - 1), true
}

func associatedText(field string) string {
	var text strings.Builder
	for _, part := range strings.Split(field, ":") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > utf8.MaxRune || !utf8.ValidRune(rune(n)) || !unicode.IsPrint(rune(n)) {
			return ""
		}
		text.WriteRune(rune(n))
	}
	return text.String()
}
