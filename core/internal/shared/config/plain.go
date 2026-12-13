package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// The config is still a shell script, which the bash beam runs (until phase 8's part A6). Go
// reads it only when every line is one it reads exactly as bash does: blank, a comment, or one
// plain assignment (plainLine). Anything else is bash's to read, never a guess here; and a
// change that could break such a file isn't made (editable).

// plainName is a setting's name: BEAM_TV_living, DLNA_PORT. The bash beam's own variables with
// small letters (want_tv) aren't ones.
var plainName = regexp.MustCompile(`^(?:BEAM_[A-Za-z0-9_]+|[A-Z][A-Z0-9_]*)$`)

// shellNames are the names that aren't just a setting when bash runs the config: what bash
// itself or the programs it starts go by, and the bash beam's own variables set before it.
var shellNames = regexp.MustCompile(`^(?:HOME|PATH|PWD|OLDPWD|SHELL|USER|LOGNAME|TERM|TZ|LANG|LANGUAGE|IFS|ENV|` +
	`E?UID|PPID|GROUPS|S?RANDOM|SECONDS|LINENO|HOSTNAME|HOSTTYPE|OSTYPE|MACHTYPE|OPT(?:IND|ARG|ERR)|DIRSTACK|` +
	`FUNCNAME|PIPESTATUS|SHELLOPTS|SHLVL|POSIXLY_CORRECT|PS[0-9]|GLOBIGNORE|TIMEFORMAT|REPLY|CDPATH|FIGNORE|TMPDIR|` +
	`(?:XDG|LC|LD|DYLD|LOG|COMP|BEAM_CORE)_.*|(?:BASH|PYTHON|HIST|EPOCH).*|` +
	`SELF|SHARE|CORE|REBUILD_CORE|NO_CORE|CONF|LEARNED|SETTINGS|LOGS_USAGE|BEAM_(?:DIR|LOG|ERRFILE|SCRIPT|LOG_CMD|LOG_START|LOG_QUIET))$`)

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
			if i+1 == len(l) || !quoted && l[i+1] >= 0x80 {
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

// Source reads the learned file and then the config as bash does, and sets in the environment
// what their lines set, when one uses a variable: the $NAMEs in the settings read afterwards
// are those, each line seeing the ones before it. False when only bash can read them, with
// nothing to go by here then.
func Source() (bool, error) {
	var lines []string
	set := map[string]bool{}
	uses := false
	for _, f := range []string{LearnedFile(), ConfigFile()} {
		text, _, err := readText(f)
		if err != nil {
			return false, err
		}
		for _, l := range strings.Split(text, "\n") {
			key, vars, ok := plainLine(l)
			if !ok {
				return false, nil
			}
			for _, v := range vars {
				_, there := os.LookupEnv(v)
				if !set[v] && !(there && above.MatchString(v)) {
					return false, nil
				}
				uses = true
			}
			if key != "" {
				set[key] = true
				lines = append(lines, l)
			}
		}
	}
	if !uses {
		return true, nil
	}
	for _, l := range lines {
		if key, value, ok := assignment([]rune(l)); ok {
			if words, err := shellWords(value); err == nil {
				os.Setenv(key, strings.Join(words, " "))
			}
		}
	}
	return true, nil
}

// Unsafe is why a settings file isn't changed: a change could break it, or lose what it says.
type Unsafe string

func (e Unsafe) Error() string { return string(e) }

// editable says whether the lines that set key (as assigns takes it) can be replaced, dropped or added to
// the file at path (its text) with the rest of it kept as it is: nil, or an Unsafe. Each line
// that isn't a plain one must be whole by itself (an if, a quote or a heredoc that goes on
// over other lines isn't: a line of it might be what's changed), and not be one that sets key.
func editable(path, text, key string) error {
	no := func(line int, why string) error {
		return Unsafe(fmt.Sprintf("%s isn't changed: line %d %s; edit it there", path, line, why))
	}
	sets := assigns("", key)
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.ContainsAny(l, lineEnds) {
			return no(i+1, "has a line end that isn't Unix's, or another control character")
		}
	}
	for i, l := range lines {
		if _, _, ok := plainLine(l); ok {
			continue
		}
		if strings.HasSuffix(l, `\`) || strings.Contains(l, "<<") || !wholeCommand(l) {
			return no(i+1, "is part of a longer shell command")
		}
		if sets.MatchString(l) {
			return no(i+1, "sets this in a way only a shell reads")
		}
	}
	return nil
}

// wholeCommand says whether line is a shell command by itself, as bash parses it (bash -n: it
// runs nothing).
func wholeCommand(line string) bool {
	bash, err := exec.LookPath("bash")
	if err != nil {
		return false
	}
	cmd := exec.Command(bash, "--norc", "--noprofile", "-n", "-c", line)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")} // no BASH_ENV, which bash would run
	return cmd.Run() == nil
}

// Editable says whether the file a change goes to can have the lines that set key (a name, or
// a regexp for names) changed: nil, or why not. For a change the bash beam makes, when the config is one only bash can read.
func Editable(key string) error {
	path := ConfigFile()
	if !ConfigWritable() {
		path = LearnedFile()
	}
	text, _, err := readText(path)
	if err != nil {
		return err
	}
	return editable(path, text, key)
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
