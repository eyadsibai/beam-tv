package textfmt

import (
	"errors"
	"io"
	"math"
	"os"
	"os/user"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

func TestPaths(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	for in, want := range map[string]string{"tv.jpg": "tv.jpg", "./a//b.png": "a/b.png", "~/x.png": "/home/u/x.png",
		"/a/./b/": "/a/b", "": ".", "~": "/home/u", "~no-such-user-beam/x.png": "~no-such-user-beam/x.png",
		"//net/x": "//net/x"} {
		if got := PathStr(ExpandUser(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	// ~name is that user's home, from the user database (a build sandbox has its own, so
	// the expectation comes from it too).
	if me, err := user.Current(); err == nil && me.Username != "" {
		home := strings.TrimRight(me.HomeDir, "/")
		bare := home
		if bare == "" {
			bare = "/"
		}
		for in, want := range map[string]string{"~" + me.Username + "/x.png": home + "/x.png", "~" + me.Username: bare} {
			if got := ExpandUser(in); got != want {
				t.Errorf("%q: %q, want %q", in, got, want)
			}
		}
	}
	// HOME set but empty: ~ is "/", as os.path.expanduser has it
	t.Setenv("HOME", "")
	for in, want := range map[string]string{"~/x.png": "/x.png", "~": "/"} {
		if got := ExpandUser(in); got != want {
			t.Errorf("HOME empty, %q: %q, want %q", in, got, want)
		}
	}
	// no HOME at all: the account's home, from the user database (pwd.getpwuid)
	os.Unsetenv("HOME") // t.Setenv above puts it back after the test
	if me, err := user.Current(); err == nil && me.HomeDir != "" {
		home := strings.TrimRight(me.HomeDir, "/")
		if got := ExpandUser("~/x.png"); got != home+"/x.png" {
			t.Errorf("no HOME: %q, want %q", got, home+"/x.png")
		}
	}
	for in, want := range map[string]string{"a.PNG": ".PNG", ".png": "", "a.": "", "dir.d/x": "", "x.tar.jpg": ".jpg"} {
		if got := Suffix(in); got != want {
			t.Errorf("Suffix(%q) = %q, want %q", in, got, want)
		}
	}
}

// type --stdin: the text as it came, spaces and all (beam web types "dune " then "part
// two"); a link or search (exact false) is trimmed.
func TestStdinLine(t *testing.T) {
	cases := []struct {
		in    string
		exact bool
		want  string
		err   bool
	}{
		{"dune \n", true, "dune ", false},
		{"  part two\r\n", true, "  part two", false},
		{"no newline", true, "no newline", false},
		{"  https://youtu.be/x  \n", false, "https://youtu.be/x", false},
		{"first\nsecond\n", false, "first", false},
		{"\n", true, "", true},
		{"", true, "", true},
		{"   \n", false, "", true},
		{"\xff\n", true, "", true},
		{strings.Repeat("a", StdinLineMax+1) + "\n", true, "", true},
		{strings.Repeat("a", StdinLineMax) + "\r\n", true, strings.Repeat("a", StdinLineMax), false},
		{strings.Repeat("a", StdinLineMax) + "\r\rb\n", true, "", true}, // cut off at the CRs
		{"crs\r\r\n", true, "crs", false},
	}
	for _, c := range cases {
		got, err := StdinLine(strings.NewReader(c.in), c.exact)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("StdinLine(%.20q, %v) = %q, %v", c.in, c.exact, got, err)
		}
	}
}

func TestParseFloat(t *testing.T) {
	for in, want := range map[string]float64{"0.3": 0.3, " 2 ": 2, "\t1.5\n": 1.5, "\v1.5\f": 1.5,
		"\u00851.5\u00a0": 1.5, "\u20001.5\u3000": 1.5, "1_0.5": 10.5, "-0": 0, ".5": 0.5, "5.": 5, "1e3": 1000,
		"٠.٣": 0.3, "１.５": 1.5, "١_٢": 12, "1_٢": 12, "٣e٢": 300, "𝟏.5": 1.5, "+٠.٣": 0.3,
		"+inf": math.Inf(1), "-Infinity": math.Inf(-1), "nan": math.Inf(-1), "+nan": math.Inf(-1), "-NaN": math.Inf(-1)} {
		if got, ok := ParseFloat(in); !ok || got != want {
			t.Errorf("ParseFloat(%q) = %v %v, want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "x", "0x10", "_1", "1_", "soon", "1__0", "nan(1)", "++nan", "+-nan", "infinit", "1,5",
		"\x1c1", "1\x1c", "\x1d1.5", "1.5\x1d", "\x1e1", "\x1f1", "1\x1f", "\x1cinf", "\x1cnan"} {
		if _, ok := ParseFloat(in); ok {
			t.Errorf("ParseFloat(%q) is a number", in)
		}
	}
}

// Half a list isn't what was asked for.
func TestStdinLinesThatBreakOff(t *testing.T) {
	broken := errors.New("broken")
	if got, err := StdinLines(io.MultiReader(strings.NewReader("movie"), iotest.ErrReader(broken))); !errors.Is(err, broken) {
		t.Error(got, err)
	}
	if got, err := StdinLines(strings.NewReader("a film \r\n\nb")); err != nil || !slices.Equal(got, []string{"a film ", "b"}) {
		t.Errorf("%q %v", got, err)
	}
}

// A list can hold paths with spaces and non-LF separators. Both limits count bytes.
func TestStdinLinesKeepPathsAndBoundInput(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        []string
	}{
		{"spaces and empty lines", "a\n\n  b \r\nc\n \n", []string{"a", "  b ", "c"}},
		{"characters inside a path", "part\u2028one \x0c.mkv\r\n/b.mkv", []string{"part\u2028one \x0c.mkv", "/b.mkv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := StdinLines(strings.NewReader(tc.input))
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("lines = %q, error = %v; want %q", got, err, tc.want)
			}
		})
	}
	if got, err := StdinLines(strings.NewReader(strings.Repeat("x\n", 1000))); err != nil || len(got) != 1000 {
		t.Errorf("1000 short lines gave %d lines and error %v", len(got), err)
	}
	for _, tc := range []struct{ name, input, want string }{
		{"total above one MiB", strings.Repeat("a\n", StdinMax/2+1), "more than 1024 KB came on stdin"},
		{"line above sixteen KiB", strings.Repeat("x", StdinLineMax+1), "a line on stdin is longer than 16 KB"},
		{"empty", "", "nothing came on stdin"},
		{"blank lines", "\n\n", "nothing came on stdin"},
		{"only spaces", "  \n", "nothing came on stdin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := StdinLines(strings.NewReader(tc.input))
			if err == nil || err.Error() != tc.want || len(got) != 0 {
				t.Errorf("returned %d lines with error %v; want no lines and %q", len(got), err, tc.want)
			}
		})
	}
}
