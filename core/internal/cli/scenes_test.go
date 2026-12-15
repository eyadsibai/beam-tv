package cli

import (
	"slices"
	"testing"
)

// A scene's line read as the bash beam read it: comments, then Python's shlex.split with a
// quote in the line, read -ra without
func TestSceneWords(t *testing.T) {
	for _, c := range []struct {
		line, shown string
		words       []string
		err         string
	}{
		{"cast pause", "cast pause", []string{"cast", "pause"}, ""},
		{"  cast\tpause  # a comment", "  cast\tpause ", []string{"cast", "pause"}, ""},
		{"cast https://x/v#t=10", "cast https://x/v#t=10", []string{"cast", "https://x/v#t=10"}, ""},
		{"cast pause\r", "cast pause\r", []string{"cast", "pause\r"}, ""},
		{`cast a\ b`, `cast a\ b`, []string{"cast", `a\`, "b"}, ""}, // read -r: a backslash is itself
		{`cast 'a b' "c d"`, `cast 'a b' "c d"`, []string{"cast", "a b", "c d"}, ""},
		{`cast a\ b 'c\d' "e\"f\g" ''` + "\r", `cast a\ b 'c\d' "e\"f\g" ''` + "\r", []string{"cast", "a b", `c\d`, `e"f\g`, ""}, ""},
		{`cast x'y z'w "a\\b"`, `cast x'y z'w "a\\b"`, []string{"cast", "xy zw", `a\b`}, ""},
		{`cast "a # b.mkv"`, `cast "a`, nil, "No closing quotation"}, // #260
		{`cast 'it`, `cast 'it`, nil, "No closing quotation"},
		{`cast "it\`, `cast "it\`, nil, "No escaped character"},
		{`cast 'a' \`, `cast 'a' \`, nil, "No escaped character"},
	} {
		shown, words, ok, err := sceneWords(c.line)
		if !ok || shown != c.shown || !slices.Equal(words, c.words) || (err == nil) != (c.err == "") ||
			err != nil && err.Error() != c.err {
			t.Errorf("%q: %v %q %q %v", c.line, ok, shown, words, err)
		}
	}
	for _, line := range []string{"", "   ", "\t\r", "# a film", "#", "  # further in", "\v\f"} {
		if _, _, ok, _ := sceneWords(line); ok {
			t.Errorf("%q: read as a line", line)
		}
	}
}

// bashQuote is bash's printf %q
func TestBashQuote(t *testing.T) {
	for in, want := range map[string]string{"/home/me/scenes/status": "/home/me/scenes/status", "a b": `a\ b`,
		"it's": `it\'s`, "x~y": "x~y", "~x": `\~x`, "#x": `\#x`, "a#b": "a#b", "a=b": "a=b", "a,b": `a\,b`,
		"a^b": `a\^b`, "a%b@c+d:e": "a%b@c+d:e", "é": "é", "a\tb": `$'a\tb'`, "a!b": `a\!b`, "a{b}": `a\{b\}`,
		"a*b": `a\*b`, "a$b`c": "a\\$b\\`c"} {
		if got := bashQuote(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}
