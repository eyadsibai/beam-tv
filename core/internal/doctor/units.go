package doctor

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/shared/naming"
)

// removedTools are the commands Beam no longer has, and what does their work now.
var removedTools = map[string]string{
	"lgtv":      "an LG TV's commands are rimokon -t <name> tv <command> (and lgtv devmode is rimokon devmode)",
	"samsungtv": "a Samsung TV's commands are rimokon -t <name> tv <command>",
	"androidtv": "an Android TV's commands are rimokon -t <name> tv <command>",
	"cectv":     "an HDMI-CEC TV's commands are rimokon -t <name> tv <command> (and cectv find is rimokon adapters)",
}

var (
	lineGoesOn = regexp.MustCompile(`\\\r?\n`)
	// A unit's command lines: what follows systemd's -@+!:| prefixes. An empty one (ExecStart=,
	// which clears those before it) ends at its line: the space round the = is never a new line's
	unitExec = regexp.MustCompile(`(?m)^\s*Exec(?:Condition|Reload|(?:Start|Stop)(?:Pre|Post)?)[^\S\n]*=[^\S\n]*[-@+!:|]*(.*)$`)

	shells = []string{"sh", "bash", "dash", "zsh", "ksh", "fish"}
	// Words a command may follow, and what may come between (an option, VAR=x, timeout's 5s)
	beforeCommand = []string{"if", "then", "elif", "else", "while", "until", "do", "!", "{", "env", "exec", "command",
		"nohup", "setsid", "nice", "sudo", "time", "timeout"}
	notCommand = regexp.MustCompile(`^(?:-|\w+=|[\d.]+[smhd]?$)`)
	asksFor    = regexp.MustCompile(`^-\w*[vV]`)
	dashC      = regexp.MustCompile(`^-\w*c\w*$`)
)

// unitRuns are the commands Beam no longer has, and beam (its old name), that a unit's own run, each once, in order.
func unitRuns(text string) (found []string) {
	for _, m := range unitExec.FindAllStringSubmatch(lineGoesOn.ReplaceAllString(text, " "), -1) {
		words, closed := shellWords(m[1], "")
		if !closed {
			words = strings.Fields(m[1])
		}
		for _, command := range split(words, ";") { // systemd's own ; between commands
			found = append(found, removedIn(command)...)
		}
	}
	var once []string
	for _, f := range found {
		if !slices.Contains(once, f) {
			once = append(once, f)
		}
	}
	return once
}

// removedIn are the commands Beam no longer has that this one (its words) runs, in order: as
// the program, after env and the like, or in a shell's -c script. Not as an argument.
func removedIn(words []string) (found []string) {
	for len(words) > 0 && (slices.Contains(beforeCommand, filepath.Base(words[0])) || notCommand.MatchString(words[0])) {
		if words[0] == "command" && len(words) > 1 && asksFor.MatchString(words[1]) {
			return nil // command -v lgtv only asks whether there's one
		}
		words = words[1:]
	}
	if len(words) == 0 {
		return nil
	}
	name := filepath.Base(words[0])
	if slices.Contains(shells, name) {
		for i := 1; i < len(words)-1; i++ {
			if !dashC.MatchString(words[i]) {
				continue
			}
			script, closed := shellWords(words[i+1], ";&|()")
			if !closed {
				return nil // the shell would refuse it too
			}
			for _, command := range split(script, ";&|()") {
				found = append(found, removedIn(command)...)
			}
			return found
		}
		return nil
	}
	if removedTools[name] != "" || name == naming.Old {
		return []string{name}
	}
	return nil
}

// split is words in runs, split at each word made of the characters in ends.
func split(words []string, ends string) [][]string {
	runs := [][]string{nil}
	for _, w := range words {
		if w != "" && strings.Trim(w, ends) == "" {
			runs = append(runs, nil)
		} else {
			runs[len(runs)-1] = append(runs[len(runs)-1], w)
		}
	}
	return runs
}

// shellWords is text in a shell's words: quotes and backslashes are taken out, and a run of
// the characters in marks is a word of its own, spaces round it or not. closed is false when a
// quote doesn't end.
func shellWords(text, marks string) (words []string, closed bool) {
	var word strings.Builder
	in := false // a word has begun, if only with a pair of quotes
	end := func() {
		if in {
			words = append(words, word.String())
			word.Reset()
			in = false
		}
	}
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case strings.IndexByte(" \t\r\n", c) >= 0:
			end()
		case strings.IndexByte(marks, c) >= 0:
			end()
			n := len(text[i:]) - len(strings.TrimLeft(text[i:], marks))
			words = append(words, text[i:i+n])
			i += n - 1
		case c == '\\':
			if i++; i == len(text) {
				return nil, false
			}
			word.WriteByte(text[i])
			in = true
		case c == '\'' || c == '"':
			in = true
			for i++; i < len(text) && text[i] != c; i++ {
				// within "..." a backslash is itself but before a quote or another
				if c == '"' && text[i] == '\\' && i+1 < len(text) && (text[i+1] == '"' || text[i+1] == '\\') {
					i++
				}
				word.WriteByte(text[i])
			}
			if i == len(text) {
				return nil, false
			}
		default:
			word.WriteByte(c)
			in = true
		}
	}
	end()
	return words, true
}
