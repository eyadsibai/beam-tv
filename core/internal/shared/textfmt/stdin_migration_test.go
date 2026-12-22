package textfmt

import (
	"strings"
	"testing"
)

// The complete first-line boundary corpus from the old stdin_line contract.
func TestStdinLineMigrationBoundaryAndPrivacy(t *testing.T) {
	line := strings.Repeat("x", StdinLineMax)
	for _, suffix := range []string{"\n", "", "\r\n"} {
		if got, err := StdinLine(strings.NewReader(line+suffix), false); err != nil || got != line {
			t.Errorf("valid limit plus %q: got %d bytes, error %v", suffix, len(got), err)
		}
	}
	for _, input := range []string{line + "x", line + "x\n", strings.Repeat("x", StdinLineMax*4), line + "\r\rb\n"} {
		if got, err := StdinLine(strings.NewReader(input), false); got != "" || err == nil || err.Error() != "the line on stdin is longer than 16 KB" {
			t.Errorf("overlong line (%d bytes): got %d bytes, error %v", len(input), len(got), err)
		}
	}
	for input, want := range map[string]string{
		"  https://a/b  \nignored\n": "https://a/b", "no newline": "no newline", "crlf\r\n": "crlf",
	} {
		if got, err := StdinLine(strings.NewReader(input), false); err != nil || got != want {
			t.Errorf("first line %q: got %q, error %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"", "\n\n", "  \n"} {
		if got, err := StdinLine(strings.NewReader(input), false); got != "" || err == nil || err.Error() != "nothing came on stdin" {
			t.Errorf("empty line %q: got %q, error %v", input, got, err)
		}
	}
	// This synthetic input contains a would-be secret. It must not be echoed.
	if got, err := StdinLine(strings.NewReader("s3cret-t0ken\xff\n"), false); got != "" || err == nil || err.Error() != "what came on stdin isn't UTF-8 text" {
		t.Error("invalid UTF-8 did not produce the private first-line error")
	}
}
