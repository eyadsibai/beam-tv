package cli

import (
	"slices"
	"testing"
)

// A scene's line: its comment, then Python's shlex.split's words with a quote in the line,
// read -ra's without, as the bash beam had them, but for a # in quotes (#260)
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
		// #260: a # in quotes is the word's; a comment's quotes are the comment's
		{`cast "a # b.mkv" 'c #d'  # it's`, `cast "a # b.mkv" 'c #d' `, []string{"cast", "a # b.mkv", "c #d"}, ""},
		{`cast "a \" # b"`, `cast "a \" # b"`, []string{"cast", `a " # b`}, ""},
		{`cast a\ #b`, `cast a\`, []string{"cast", `a\`}, ""},                   // no quote: read -r's, the \ is itself
		{`cast "a" b\ #c`, `cast "a" b\ #c`, []string{"cast", "a", "b #c"}, ""}, // a quote: an escaped space starts no word
		// Which of the two it is, the command says, not its comment: a quote in the comment is the
		// comment's, so this is read -r's as `cast a\ # comment` is
		{`cast a\ # it's`, `cast a\`, []string{"cast", `a\`}, ""},
		{`cast a\ #"b"`, `cast a\`, []string{"cast", `a\`}, ""},
		// and with a quote in the command, the # after an escaped space is the word's, as a shell has it
		{`cast "x" a\ # it's`, `cast "x" a\ # it's`, nil, "a quote that isn't closed"},
		{`cast a\"b # c`, `cast a\"b`, []string{"cast", `a"b`}, ""},
		{`cast 'it`, `cast 'it`, nil, "a quote that isn't closed"},
		{`cast "it # a`, `cast "it # a`, nil, "a quote that isn't closed"},
		{`cast "it\`, `cast "it\`, nil, `a \ at the end of the line`},
		{`cast 'a' \`, `cast 'a' \`, nil, `a \ at the end of the line`},
	} {
		shown, words, ok, err := sceneWords(c.line)
		if !ok || shown != c.shown || !slices.Equal(words, c.words) || (err == nil) != (c.err == "") ||
			err != nil && err.Error() != c.err {
			t.Errorf("%q: %v %q %q %v", c.line, ok, shown, words, err)
		}
	}
	for _, line := range []string{"", "   ", "\t\r", "# a film", "#", "  # further in", "\v\f", "# it's"} {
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
