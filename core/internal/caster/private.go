package caster

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var hasLink = regexp.MustCompile(`(?i)https?://`)

// LinksOnStdin is what cast play or add is run with by a program whose own words are private (a scene's line):
// any program on the computer can read a command line, and a link may have a token in it. From the first link
// on, what's to play is input, a line each, and rest ends in --stdin; what's before it stays, so that the order
// does. A link that can't go there, as an option's value or beside an option that isn't known here, is an
// error, which doesn't quote it. With no link, rest is args.
func LinksOnStdin(args []string) (rest []string, input string, err error) {
	if !slices.ContainsFunc(args, hasLink.MatchString) {
		return args, "", nil
	}
	var lines strings.Builder
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			if lines.Len() == 0 && !looksLikeURL(a) {
				rest = append(rest, a)
			} else {
				lines.WriteString(a + "\n")
			}
			continue
		}
		option, value, joined := strings.Cut(a, "=")
		switch {
		case a == "--stdin": // it's added at the end
		case a == "--all" || slices.Contains(playFlags, a):
			rest = append(rest, a)
		case slices.Contains(playValues, option):
			rest = append(rest, a)
			if !joined {
				if i++; i == len(args) || strings.HasPrefix(args[i], "--") {
					return nil, "", fmt.Errorf("%s has no value", option)
				}
				value = args[i]
				rest = append(rest, value)
			}
			if hasLink.MatchString(value) {
				return nil, "", fmt.Errorf("%s can't have a link", option)
			}
		default:
			return nil, "", fmt.Errorf("unknown option %s", option)
		}
	}
	if lines.Len() == 0 { // it's in the middle of a file's name
		return args, "", nil
	}
	return append(rest, "--stdin"), lines.String(), nil
}
