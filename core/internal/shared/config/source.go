package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

var (
	variableRe = regexp.MustCompile(`\$(?:[A-Za-z_][A-Za-z0-9_]*|\{[A-Za-z_][A-Za-z0-9_]*\})`)
	commentRe  = regexp.MustCompile(`^` + space + `*#`)
)

// Source sets in the environment what the bash beam has set once it has sourced the learned
// file and then the config (set -a), each line seeing the ones before it: the $NAMEs in the
// settings read afterwards are those. Only when one of them uses a variable; without one it
// changes nothing. False when a line needs the shell (a command, more than $NAME and ${NAME},
// or a variable that's set nowhere: bash has some of its own, and stops at the others): then
// only the bash beam can tell what it means.
func Source() (bool, error) {
	var lines []string
	uses := false
	for _, f := range []string{LearnedFile(), ConfigFile()} {
		if !exists(f) {
			continue
		}
		have, _, err := readLines(f)
		if err != nil {
			return false, err
		}
		for _, l := range have {
			if commentRe.MatchString(l) {
				continue
			}
			lines = append(lines, l)
			if strings.ContainsAny(l, "$`") {
				uses = true
				if strings.ContainsAny(variableRe.ReplaceAllString(l, ""), "$`") {
					return false, nil
				}
			}
		}
	}
	if !uses {
		return true, nil
	}
	for _, l := range lines {
		for _, v := range variableRe.FindAllString(l, -1) {
			if _, set := os.LookupEnv(strings.Trim(v, "${}")); !set {
				return false, nil
			}
		}
		if key, value, ok := assignment([]rune(l)); ok {
			if words, err := shellWords(value); err == nil {
				os.Setenv(key, strings.Join(words, " "))
			}
		}
	}
	return true, nil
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
