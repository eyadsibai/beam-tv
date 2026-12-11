// Package config reads Beam's settings exactly as .local/share/beam/tvcommon.py does:
// ~/.config/beam/config (shell syntax) over ~/.local/state/beam/learned, TVs merged field
// by field, and the keys folder beside the config. The contract tests in tests/contract
// hold both to the same output.
package config

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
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
	"googletv": "androidtv", "dlna": "dlna", "other": "dlna", "chromecast": "chromecast",
	"googlecast": "chromecast", "nest": "chromecast", "cec": "cec", "hdmi": "cec", "hdmicec": "cec"}

// SpeakerKinds maps the kinds a speaker may be written as to Beam's own.
var SpeakerKinds = map[string]string{"sonos": "sonos", "heos": "heos", "denon": "heos", "marantz": "heos",
	"musiccast": "musiccast", "yamaha": "musiccast"}

func home() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	if u, err := user.Current(); err == nil {
		return u.HomeDir
	}
	return "/"
}

// ConfigDir is $XDG_CONFIG_HOME/beam, or ~/.config/beam.
func ConfigDir() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(home(), ".config")
	}
	return filepath.Join(base, "beam")
}

// ConfigFile is the settings file, ~/.config/beam/config.
func ConfigFile() string { return filepath.Join(ConfigDir(), "config") }

// LearnedFile is where what the tools learn goes when the config is read-only.
func LearnedFile() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		base = filepath.Join(home(), ".local", "state")
	}
	return filepath.Join(base, "beam", "learned")
}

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
func shellWords(text []rune) ([]string, error) {
	var words []string
	var word strings.Builder
	var lit []rune // characters waiting to be expanded (bare or in double quotes)
	started := false
	flush := func() {
		if len(lit) > 0 {
			word.WriteString(expand(string(lit)))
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

// expand replaces $VAR and ${VAR} with the environment's value (unset is empty).
func expand(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		if text[i] != '$' {
			b.WriteByte(text[i])
			i++
			continue
		}
		if i+1 < len(text) && text[i+1] == '{' {
			if n := identLen(text[i+2:]); n > 0 && i+2+n < len(text) && text[i+2+n] == '}' {
				b.WriteString(os.Getenv(text[i+2 : i+2+n]))
				i += n + 3
				continue
			}
		}
		if n := identLen(text[i+1:]); n > 0 {
			b.WriteString(os.Getenv(text[i+1 : i+1+n]))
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

// ReadSettings parses the file at path; a file that can't be read gives no settings.
// Like Python's read_text, \r\n and \r become \n.
func ReadSettings(path string) (*Dict, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return NewDict(), nil
	}
	if !utf8.Valid(data) {
		return nil, NotUTF8{path, data}
	}
	return ParseSettings(string(data)), nil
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
// by field. Unlike tvcommon.settings() it never migrates an old layout: beam does that.
func Settings() (*Dict, error) {
	learned, err := ReadSettings(LearnedFile())
	if err != nil {
		return nil, err
	}
	conf, err := ReadSettings(ConfigFile())
	if err != nil {
		return nil, err
	}
	out := learned.Copy()
	out.Update(conf)
	for _, key := range learned.Keys() {
		if conf.Has(key) && IsTVKey(key) {
			out.Set(key, FormatTV(MergeTV(ParseTV(learned.Value(key)), ParseTV(conf.Value(key)))))
		}
	}
	return out, nil
}

// linkFields are speaker= and sonos=: one setting, the TV's speaker, spelled for its kind.
var linkFields = []string{"speaker", "sonos"}

// MergeTV is a TV's fields from the learned file, overridden by the config's field by
// field; but a link (speaker= or sonos=) in the config replaces the learned one, whichever
// way either is written.
func MergeTV(learned, conf *Dict) *Dict {
	out := learned.Copy()
	for _, k := range linkFields {
		if conf.Value(k) != "" {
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

// NeedsMigration says whether there's a settings layout from before Beam (~/.config/media,
// lgtv or samsungtv) that tvcommon.py hasn't moved over yet. beam-core reads settings but
// leaves that move to Python, so its commands hand over to the Python ones until it's done.
func NeedsMigration() bool {
	if _, err := os.Stat(filepath.Join(filepath.Dir(LearnedFile()), "migrated")); err == nil {
		return false
	}
	base := filepath.Dir(ConfigDir())
	for _, d := range []string{"media", "lgtv", "samsungtv"} {
		if _, err := os.Stat(filepath.Join(base, d)); err == nil {
			return true
		}
	}
	return false
}
