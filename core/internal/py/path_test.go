package py

import (
	"os/user"
	"strings"
	"testing"
)

func TestPaths(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	for in, want := range map[string]string{"tv.jpg": "tv.jpg", "./a//b.png": "a/b.png", "~/x.png": "/home/u/x.png",
		"/a/./b/": "/a/b", "": ".", "~": "/home/u", "~no-such-user-beam/x.png": "~no-such-user-beam/x.png",
		"~root/x.png": "/root/x.png", "~root": "/root", "//net/x": "//net/x"} {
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
	}
	for _, c := range cases {
		got, err := StdinLine(strings.NewReader(c.in), c.exact)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("StdinLine(%.20q, %v) = %q, %v", c.in, c.exact, got, err)
		}
	}
}

func TestParseFloat(t *testing.T) {
	for in, want := range map[string]float64{"0.3": 0.3, " 2 ": 2, "1_0.5": 10.5, "-0": 0, ".5": 0.5, "5.": 5, "1e3": 1000} {
		if got, ok := ParseFloat(in); !ok || got != want {
			t.Errorf("ParseFloat(%q) = %v %v, want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "x", "0x10", "_1", "1_", "soon", "1__0"} {
		if _, ok := ParseFloat(in); ok {
			t.Errorf("ParseFloat(%q) is a number", in)
		}
	}
}
