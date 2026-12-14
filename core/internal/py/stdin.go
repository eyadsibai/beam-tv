package py

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// StdinLineMax is the longest line StdinLine takes.
const StdinLineMax = 16 * 1024

// StdinLine is tvcommon.stdin_line: the first line from r, read a byte at a time so
// nothing past it is taken, at most 16 KB, and trimmed. With exact (text to type) only the
// line ending goes: "dune " keeps its space, as stdin_line(exact=True).
func StdinLine(r io.Reader, exact bool) (string, error) {
	var buf []byte
	one := make([]byte, 1)
	for len(buf) < StdinLineMax+2 {
		n, err := r.Read(one)
		if n == 1 {
			buf = append(buf, one[0])
			if one[0] == '\n' {
				break
			}
		}
		if err != nil {
			break
		}
	}
	line := strings.TrimRight(string(buf), "\r\n")
	// judged with its line ending (LF, CRLF) only gone: a full read that stops at a CR
	// isn't a whole line, however many CRs TrimRight drops
	ended := strings.TrimSuffix(strings.TrimSuffix(string(buf), "\n"), "\r")
	if len(ended) > StdinLineMax {
		return "", fmt.Errorf("the line on stdin is longer than %d KB", StdinLineMax/1024)
	}
	if !utf8.ValidString(line) {
		return "", errors.New("what came on stdin isn't UTF-8 text")
	}
	text := line
	if !exact {
		text = Strip(line)
	}
	if text == "" {
		return "", errors.New("nothing came on stdin")
	}
	return text, nil
}

// StdinMax is the most StdinLines takes in all.
const StdinMax = 1024 * 1024

// StdinLines is tvcommon.stdin_lines: every line of r that isn't blank, as it is (links and
// paths, one each). A line ends at LF, and a CR before it: a path may hold any other character.
func StdinLines(r io.Reader) ([]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, StdinMax+1))
	if err != nil { // half a list isn't what was asked
		return nil, fmt.Errorf("can't read stdin: %w", err)
	}
	if len(data) > StdinMax {
		return nil, fmt.Errorf("more than %d KB came on stdin", StdinMax/1024)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("what came on stdin isn't UTF-8 text")
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSuffix(l, "\r")
		if len(l) > StdinLineMax {
			return nil, fmt.Errorf("a line on stdin is longer than %d KB", StdinLineMax/1024)
		}
		if Strip(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return nil, errors.New("nothing came on stdin")
	}
	return lines, nil
}
