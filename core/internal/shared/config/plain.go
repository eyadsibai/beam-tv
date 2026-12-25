package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// The settings are plain values (strict.go): every line blank, a comment, or one plain
// assignment (plainLine) whose value uses no variable. No settings file is executed.

// plainName is a setting's name: BEAM_TV_living, DLNA_PORT, and the proxies that curl and
// Python read in small letters (http_proxy, https_proxy, ftp_proxy, all_proxy, no_proxy; in
// capitals, HTTPS_PROXY, they're the line before). The bash beam's own variables with small
// letters (want_tv) aren't ones.
var plainName = regexp.MustCompile(`^(?:BEAM_[A-Za-z0-9_]+|[A-Z][A-Z0-9_]*|(?:https?|ftp|all|no)_proxy)$`)

// aProxy is a proxy's name in any case: one neither in small letters nor in capitals
// (Https_Proxy) is one that curl, Python and Go never read.
var aProxy = regexp.MustCompile(`^(?i:(?:https?|ftp|all|no)_proxy)$`)

// shellNames are the names that aren't just a setting when bash runs the config: what bash
// itself or the programs it starts go by, and the bash beam's own variables set before it.
var shellNames = regexp.MustCompile(`^(?:HOME|PATH|PWD|OLDPWD|SHELL|USER|LOGNAME|TERM|TZ|LANG|LANGUAGE|IFS|ENV|` +
	`E?UID|PPID|GROUPS|S?RANDOM|SECONDS|LINENO|HOSTNAME|HOSTTYPE|OSTYPE|MACHTYPE|OPT(?:IND|ARG|ERR)|DIRSTACK|` +
	`FUNCNAME|PIPESTATUS|SHELLOPTS|SHLVL|POSIXLY_CORRECT|PS[0-9]|GLOBIGNORE|TIMEFORMAT|REPLY|CDPATH|FIGNORE|TMPDIR|` +
	`(?:XDG|LC|LD|DYLD|LOG|COMP|BEAM_CORE)_.*|(?:BASH|PYTHON|HIST|EPOCH).*|` +
	`SELF|SHARE|CORE|REBUILD_CORE|NO_CORE|CORE_WHY|TV_API|SETUP_COMMANDS|CONF|LEARNED|SETTINGS|LOGS_USAGE|BEAM_(?:DIR|LOG|ERRFILE|SCRIPT|STARTED_AS|LOG_CMD|LOG_START|LOG_QUIET))$`)

// above are the variables a setting may use from the environment; any other must be set by a
// line before it.
var above = regexp.MustCompile(`^(?:HOME|USER|LOGNAME|XDG_(?:CONFIG|STATE|DATA|CACHE)_HOME)$`)

// lineEnds are what Python's splitlines takes for the end of a line and bash doesn't, and NUL,
// which bash drops.
const lineEnds = "\x00\r\v\f\x1c\x1d\x1e\u0085  "

func blank(c byte) bool { return c == ' ' || c == '\t' }

// plainLine reads a line that is blank, a comment (key "") or one assignment, with export or
// without: NAME=value, the value one word of quotes, backslashes and letters, with a comment
// after it or not. uses are the variables in it ($NAME, ${NAME}). ok is false for any other:
// a second word, a command, a quote or a line that goes on, an unquoted character that may
// mean something to the shell.
func plainLine(line string) (key string, uses []string, ok bool) {
	if strings.ContainsAny(line, lineEnds) {
		return "", nil, false
	}
	l := strings.TrimLeft(line, " \t")
	if l == "" || l[0] == '#' {
		return "", nil, true
	}
	if rest, found := strings.CutPrefix(l, "export"); found && rest != "" && blank(rest[0]) {
		l = strings.TrimLeft(rest, " \t")
	}
	key, l, ok = strings.Cut(l, "=")
	if !ok || !plainName.MatchString(key) || shellNames.MatchString(key) {
		return "", nil, false
	}
	quoted := false // in "..."
	for i := 0; i < len(l); i++ {
		c := l[i]
		switch {
		case c == '$':
			rest, braced := strings.CutPrefix(l[i+1:], "{")
			n := identLen(rest)
			if n == 0 || braced && (n == len(rest) || rest[n] != '}') {
				return "", nil, false
			}
			uses = append(uses, rest[:n])
			i += n
			if braced {
				i += 2
			}
		case c == '`':
			return "", nil, false
		case c == '\\':
			if i+1 == len(l) {
				return "", nil, false
			}
			if !quoted || strings.IndexByte("\"\\$`", l[i+1]) >= 0 {
				i++
			}
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '\'':
			end := strings.IndexByte(l[i+1:], '\'')
			if end < 0 {
				return "", nil, false
			}
			i += end + 1
		case blank(c): // the value's end: a comment or nothing after it
			rest := strings.TrimLeft(l[i:], " \t")
			return key, uses, rest == "" || rest[0] == '#'
		case c == '#' && i == 0: // NAME=#x is "#x" to bash and nothing to tvcommon
			return "", nil, false
		case isAlpha(c) || c >= '0' && c <= '9' || strings.IndexByte("_./:,@%+=-#", c) >= 0:
		default:
			return "", nil, false
		}
	}
	return key, uses, !quoted
}

// Describe is a settings error for people: NotUTF8 says which file, and where in it.
func Describe(err error) string {
	var e NotUTF8
	if errors.As(err, &e) {
		start, _, _ := utf8Error(e.data)
		return fmt.Sprintf("can't read %s: it isn't UTF-8 text (byte 0x%02x on line %d)", e.Path, e.data[start],
			1+bytes.Count(e.data[:start], []byte("\n")))
	}
	return err.Error()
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
