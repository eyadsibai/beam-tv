// Package config reads and writes Beam's plain settings and merges the learned and configured TV fields.
package config

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// Prefixes of the TV and speaker settings.
const (
	TVPrefix      = "BEAM_TV_"
	SonosPrefix   = "BEAM_SONOS_"
	SpeakerPrefix = "BEAM_SPEAKER_"
)

// TVKinds maps the kinds a config may name to Beam's own.
var TVKinds = map[string]string{"lg": "lg", "lgtv": "lg", "webos": "lg", "samsung": "samsung",
	"samsungtv": "samsung", "tizen": "samsung", "android": "androidtv", "androidtv": "androidtv",
	"googletv": "androidtv", "roku": "roku", "rokutv": "roku", "dlna": "dlna", "other": "dlna", "chromecast": "chromecast",
	"googlecast": "chromecast", "nest": "chromecast", "cec": "cec", "hdmi": "cec", "hdmicec": "cec"}

// CastAddressVariable is the one that casting goes by before the TV's own, whatever its kind.
const CastAddressVariable = "CAST_HOST"

// AddressVariable is the variable that gives a TV of the kind another address for one command (or,
// for HDMI-CEC, another adapter): "" for a kind that has none.
func AddressVariable(kind string) string {
	switch kind {
	case "lg":
		return "LGTV_HOST"
	case "samsung":
		return "SAMSUNGTV_HOST"
	case "androidtv":
		return "ANDROIDTV_HOST"
	case "roku":
		return "ROKUTV_HOST"
	case "chromecast", "dlna":
		return CastAddressVariable
	case "cec":
		return "CECTV_ADAPTER"
	}
	return ""
}

// OtherAddress is the address that a TV of the kind has for this command instead of its own:
// what AddressVariable's variable says, "" when it says nothing.
func OtherAddress(kind string) string {
	if v := AddressVariable(kind); v != "" {
		return os.Getenv(v)
	}
	return ""
}

// SpeakerKinds maps the kinds a speaker may be written as to Beam's own.
var SpeakerKinds = map[string]string{"sonos": "sonos", "heos": "heos", "denon": "heos", "marantz": "heos",
	"musiccast": "musiccast", "yamaha": "musiccast", ReceiverKind: ReceiverKind}

// Omission and an explicit default must preserve the same endpoint during setup.
var defaultSpeakerPorts = map[string]string{ReceiverKind: "23"}

func home() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	if u, err := user.Current(); err == nil {
		return u.HomeDir
	}
	return "/"
}

// folder is Beam's in what the variable says, or in this one of the home folder's:
// naming.Path says by which name.
func folder(variable string, orInHome ...string) string {
	base := os.Getenv(variable)
	if base == "" {
		base = filepath.Join(append([]string{home()}, orInHome...)...)
	}
	return naming.Path(base)
}

// ConfigDir is $XDG_CONFIG_HOME/rimokon, or ~/.config/rimokon; beam there before the rename.
func ConfigDir() string { return folder("XDG_CONFIG_HOME", ".config") }

// StateDir is ~/.local/state/rimokon, or beam: what the tools learn and remember between runs.
func StateDir() string { return folder("XDG_STATE_HOME", ".local", "state") }

// ProfilePath identifies a settings or state profile by its resolved XDG
// parent. Moving the managed folder inside it doesn't change that identity.
func ProfilePath(parent string) string { return resolve(parent) }

// CacheDir is ~/.cache/rimokon, or beam: pictures, which can go at any time.
func CacheDir() string { return folder("XDG_CACHE_HOME", ".cache") }

// ConfigFile is the user settings file, config.toml in ConfigDir.
func ConfigFile() string { return filepath.Join(ConfigDir(), "config.toml") }

// LearnedFile is where what the tools learn goes when the config is read-only.
func LearnedFile() string { return filepath.Join(StateDir(), "learned") }

// ParseSettings reads KEY=value lines as the shell reads them (quotes, export, $VAR),
// skipping comments and lines that don't parse.
func ParseSettings(text string) *Dict {
	out := NewDict()
	for _, line := range py.SplitLines(text) {
		key, value, ok := assignment([]rune(line))
		if !ok {
			continue
		}
		words, err := shellWords(value)
		if err != nil {
			continue
		}
		out.Set(key, strings.Join(words, " "))
	}
	return out
}

// assignment matches `\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$`.
func assignment(line []rune) (key string, value []rune, ok bool) {
	i := 0
	for i < len(line) && py.IsSpace(line[i]) {
		i++
	}
	if j := i + 6; j < len(line) && string(line[i:j]) == "export" && py.IsSpace(line[j]) {
		for j < len(line) && py.IsSpace(line[j]) {
			j++
		}
		if key, value, ok = name(line, j); ok {
			return
		}
	}
	return name(line, i)
}

func name(line []rune, i int) (string, []rune, bool) {
	start := i
	for i < len(line) && (line[i] == '_' || line[i] < 0x80 && (isAlpha(byte(line[i])) || i > start && line[i] >= '0' && line[i] <= '9')) {
		i++
	}
	if i == start || i >= len(line) || line[i] != '=' {
		return "", nil, false
	}
	return string(line[start:i]), line[i+1:], true
}

func isAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

var errUnclosed = errors.New("no closing quotation")

// shellWords splits a value the way bash reads it: '...' is literal, "..." and bare words
// expand $VAR, backslashes escape, # at the start of a word starts a comment.
func shellWords(text []rune) ([]string, error) { return shellWordsWith(text, os.Getenv) }

// shellWordsWith is shellWords with the variables' values from get.
func shellWordsWith(text []rune, get func(string) string) ([]string, error) {
	var words []string
	var word strings.Builder
	var lit []rune // characters waiting to be expanded (bare or in double quotes)
	started := false
	flush := func() {
		if len(lit) > 0 {
			word.WriteString(expand(string(lit), get))
			lit = lit[:0]
		}
	}
	n := len(text)
	for i := 0; i < n; {
		c := text[i]
		switch {
		case c == ' ' || c == '\t':
			if started {
				flush()
				words = append(words, word.String())
				word.Reset()
				started = false
			}
			i++
		case c == '#' && !started:
			i = n
		case c == '\'':
			end := -1
			for j := i + 1; j < n; j++ {
				if text[j] == '\'' {
					end = j
					break
				}
			}
			if end < 0 {
				return nil, errUnclosed
			}
			flush()
			word.WriteString(string(text[i+1 : end]))
			started, i = true, end+1
		case c == '"':
			flush() // the quotes end a variable name: "$HOME"x is $HOME then x
			i++
			for {
				if i >= n {
					return nil, errUnclosed
				}
				c = text[i]
				if c == '"' {
					flush()
					i++
					break
				}
				if c == '\\' && i+1 < n && strings.ContainsRune("\"\\$`", text[i+1]) {
					flush()
					word.WriteRune(text[i+1])
					i += 2
				} else {
					lit = append(lit, c)
					i++
				}
			}
			started = true
		case c == '\\':
			if i+1 < n {
				flush()
				word.WriteRune(text[i+1])
			}
			started, i = true, i+2
		default:
			lit = append(lit, c)
			started, i = true, i+1
		}
	}
	if started {
		flush()
		words = append(words, word.String())
	}
	return words, nil
}

// expand replaces $VAR and ${VAR} with get's value (unset is empty).
func expand(text string, get func(string) string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		if text[i] != '$' {
			b.WriteByte(text[i])
			i++
			continue
		}
		if i+1 < len(text) && text[i+1] == '{' {
			if n := identLen(text[i+2:]); n > 0 && i+2+n < len(text) && text[i+2+n] == '}' {
				b.WriteString(get(text[i+2 : i+2+n]))
				i += n + 3
				continue
			}
		}
		if n := identLen(text[i+1:]); n > 0 {
			b.WriteString(get(text[i+1 : i+1+n]))
			i += n + 1
			continue
		}
		b.WriteByte('$')
		i++
	}
	return b.String()
}

func identLen(s string) int {
	i := 0
	for i < len(s) && (s[i] == '_' || isAlpha(s[i]) || i > 0 && s[i] >= '0' && s[i] <= '9') {
		i++
	}
	return i
}

// NotUTF8 is the error for a settings file Python couldn't decode (it stops there too).
// Its text is Python's UnicodeDecodeError's, and like that error (a ValueError) it ends
// tvcommon with status 2.
type NotUTF8 struct {
	Path string
	data []byte
}

func (e NotUTF8) Error() string {
	start, end, reason := utf8Error(e.data)
	if end == start+1 {
		return fmt.Sprintf("'utf-8' codec can't decode byte 0x%02x in position %d: %s", e.data[start], start, reason)
	}
	return fmt.Sprintf("'utf-8' codec can't decode bytes in position %d-%d: %s", start, end-1, reason)
}

// utf8Error finds the first bytes of data that aren't UTF-8 the way CPython's decoder
// does: the bad sequence is [start, end), its longest valid beginning (at least one byte).
func utf8Error(data []byte) (start, end int, reason string) {
	for i := 0; i < len(data); {
		c := data[i]
		if c < 0x80 {
			i++
			continue
		}
		n, lo, hi := 0, byte(0x80), byte(0xbf) // continuation bytes, and the first one's range
		switch {
		case c >= 0xc2 && c <= 0xdf:
			n = 1
		case c == 0xe0:
			n, lo = 2, 0xa0
		case c == 0xed:
			n, hi = 2, 0x9f
		case c >= 0xe1 && c <= 0xef:
			n = 2
		case c == 0xf0:
			n, lo = 3, 0x90
		case c == 0xf4:
			n, hi = 3, 0x8f
		case c >= 0xf1 && c <= 0xf3:
			n = 3
		default:
			return i, i + 1, "invalid start byte"
		}
		j := i + 1
		for k := 0; k < n; k, j = k+1, j+1 {
			if j >= len(data) {
				return i, j, "unexpected end of data"
			}
			if b := data[j]; b < lo || b > hi {
				return i, j, "invalid continuation byte"
			}
			lo, hi = 0x80, 0xbf
		}
		i = j
	}
	return len(data), len(data), ""
}

// ReadSettings reads a TOML user document. The machine-written learned file
// is read only by ReadDispatchSettings, and the legacy user file only by the converter.
func ReadSettings(path string) (*Dict, error) {
	if !strings.HasSuffix(path, ".toml") {
		return nil, fmt.Errorf("settings file must be TOML: %s", path)
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) && !isLink(path) {
		return NewDict(), nil
	}
	if err != nil {
		return nil, Unreadable{path, err}
	}
	if !utf8.Valid(data) {
		return nil, NotUTF8{path, data}
	}
	return parseTOML(path, string(data))
}

// IsTVKey: BEAM_TV_<name>, name lowercase letters, digits and _.
func IsTVKey(key string) bool {
	return strings.HasPrefix(key, TVPrefix) && isName(key[len(TVPrefix):])
}

func isName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// Settings is every saved setting: the learned file overridden by the config, TVs field
// by field. Only the explicit converter reads the former user file.
func Settings() (*Dict, error) {
	snapshot, err := ReadDispatchSettings()
	return snapshot.Values, err
}

// merged is the learned file's settings under the config's.
func merged(learned, conf *Dict) *Dict {
	out := learned.Copy()
	out.Update(conf)
	for _, key := range learned.Keys() {
		if conf.Has(key) && IsTVKey(key) {
			out.SetRecord(key, MergeTV(learned.Record(key), conf.Record(key)))
		}
	}
	return out
}

// linkFields are speaker= and sonos=: one setting, the TV's speaker, spelled for its kind.
var linkFields = []string{"speaker", "sonos"}

// MergeTV is a TV's fields from the learned file, overridden by the config's field by
// field; but an explicit link (including an empty link) in the config replaces the learned one, whichever
// way either is written.
func MergeTV(learned, conf *Dict) *Dict {
	out := learned.Copy()
	for _, k := range linkFields {
		if conf.Has(k) {
			for _, l := range linkFields {
				out.Delete(l)
			}
			break
		}
	}
	out.Update(conf)
	return out
}

// Setting is a setting from the environment first, then the saved settings; def when
// neither has a non-empty value.
func Setting(name, def string) (string, error) {
	if err := requireTOML(); err != nil {
		return "", err
	}
	if v := os.Getenv(name); v != "" {
		return v, nil
	}
	s, err := Settings()
	if err != nil {
		return "", err
	}
	if v := s.Value(name); v != "" {
		return v, nil
	}
	return def, nil
}
