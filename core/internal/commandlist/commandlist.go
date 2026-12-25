// Package commandlist reads the commands a program has out of its help text, so that the help
// and the shells' completions have one list. Lines above an entry of the help name the commands
// the entry is about, each with the few words a completion shows for it:
//
//	= tvs: the TVs set up
//	= speakers: the speakers set up
//	  rimokon tvs | speakers      what's set up (* marks the TV commands go to)
//
// Text is the help without those lines. The completions' lists are written from them:
// core/internal/cli/completions_test.go.
package commandlist

import "strings"

const mark = "= "

// Command is one command as completions show it.
type Command struct {
	Name  string
	About string // it starts in lower case, but for a name, as in zsh; fish starts it with a capital
	Zsh   string // what zsh shows, where a line ends in " | zsh: other words"; else About
}

// Text is a help text as it's printed: without the lines that name the commands.
func Text(help string) string {
	var out strings.Builder
	for line := range strings.Lines(help) {
		if !strings.HasPrefix(line, mark) {
			out.WriteString(line)
		}
	}
	return out.String()
}

// Commands are the commands a help text names, in its order.
func Commands(help string) []Command {
	var out []Command
	for line := range strings.Lines(help) {
		entry, ok := strings.CutPrefix(line, mark)
		if !ok {
			continue
		}
		name, about, _ := strings.Cut(strings.TrimSuffix(entry, "\n"), ":")
		about, zsh, own := strings.Cut(strings.TrimPrefix(about, " "), " | zsh:")
		if !own {
			zsh = about
		}
		out = append(out, Command{name, about, strings.TrimPrefix(zsh, " ")})
	}
	return out
}
