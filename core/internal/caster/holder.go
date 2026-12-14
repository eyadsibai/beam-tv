package caster

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// holder is the program that listens on a TCP port, as far as this user may know: ("", 0)
// when it's another user's, or can't be told.
type holder struct {
	name string
	pid  int
}

// programName is what a person would call the program with this command line: a script by its
// own name, not its interpreter's ("python3 -B /usr/bin/cast daemon" is cast). Nothing else of
// the command line is said: it may hold a file's name or a link.
func programName(args []string) string {
	if len(args) == 0 {
		return ""
	}
	name := filepath.Base(args[0])
	if slices.ContainsFunc([]string{"python", "bash", "sh", "node", "perl", "ruby"}, func(i string) bool {
		return strings.TrimRight(name, "0123456789.") == i
	}) {
		for i := 1; i < len(args); i++ {
			switch a := args[i]; {
			case a == "-c" || a == "-m" || a == "-e":
				return name
			case !strings.HasPrefix(a, "-"):
				return filepath.Base(a)
			}
		}
	}
	return name
}

func (h holder) String() string { return h.name + " (process " + strconv.Itoa(h.pid) + ")" }
