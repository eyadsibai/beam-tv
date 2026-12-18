package config

import (
	"slices"
	"strings"
	"testing"
)

func TestPlainWhy(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	t.Setenv("NOT_ABOVE", "x")
	for _, c := range []struct{ lines, why string }{
		{"# a comment\n\nexport BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'  # mine\nX=\"a b\"\nY=a\"b c\"d\nZ=", ""},
		{`W='C:\x'`, ""},
		{"PORT=8799\nDLNA_PORT=$PORT", "write it as DLNA_PORT=8799"},
		{"TV=box\nBEAM_TV=\"$TV\"", "write it as BEAM_TV=box"},
		{`CAST_DIR="${HOME}/My Films"`, `write it as CAST_DIR="/home/me/My Films"`},
		{`CAST_DIR=$HOME/films`, `write it as CAST_DIR=/home/me/films`},
		{`A=a\ b`, `write it as A="a b"`},
		{`A="it's \$5"`, "write the value out, as A=value"}, // no quotes hold it plainly
		{`A="say \"hi\""`, `write it as A='say "hi"'`},
		{`A=$NOT_ABOVE`, "write the value out, as A=value"},
		{`A=$UNSET`, "write the value out, as A=value"},
		{`A="$(touch x; echo y)"`, "write the value out, as A=value"},
		{"A=`touch x`", "write the value out, as A=value"},
		// The contract seal refuses ANSI-C quotes because they can spell another setting name.
		{`BEAM_VIDEO_DIRS=$'a b'`, "write the value out, as BEAM_VIDEO_DIRS=value"},
		{`A=${B:-c}`, "write the value out, as A=value"},
		{"touch x", notALine},
		{"A=1 B=2", notALine},
		{`[ -n "$X" ] && A=1`, notALine},
		{"A=1; B=2", notALine},
		{"BEAM_VIDEO_DIRS=~/films", "write it as BEAM_VIDEO_DIRS=/home/me/films"},
		{"BEAM_VIDEO_DIRS=~", "write it as BEAM_VIDEO_DIRS=/home/me"},
		{"BEAM_VIDEO_DIRS=~bob/films", "write the value out, as BEAM_VIDEO_DIRS=value"},
		{"\ufeffBEAM_TV=box", aBOM},
		{"HOME=/x", "HOME is the environment's, not a setting; set it there instead"},
		{"export XDG_CACHE_HOME=/tmp/c", "XDG_CACHE_HOME is the environment's, not a setting; set it there instead"},
		{"HTTP_PROXY=http://127.0.0.1:3128", ""},
		{"http_proxy=http://127.0.0.1:3128\nhttps_proxy=http://127.0.0.1:3128\nftp_proxy=x\nall_proxy=socks5://127.0.0.1:1080\nno_proxy=localhost,.lan", ""},
		{"export HTTPS_PROXY=http://127.0.0.1:3128\nNO_PROXY=localhost", ""}, // or in capitals
		// but not as curl, Python and Go never read them
		{"export Https_Proxy=http://127.0.0.1:3128", "Https_Proxy is read in small letters or in capitals: " +
			"write it as https_proxy or HTTPS_PROXY"},
		{"No_proxy=x", "No_proxy is read in small letters or in capitals: write it as no_proxy or NO_PROXY"},
		{"http_proxy=$PROXY", "write the value out, as http_proxy=value"},
		{"socks_proxy=x", "socks_proxy isn't a setting, as settings' names are in capitals (CAST_HWENC): remove the line"},
		{`A="open`, notALine},
		{"size=1920x1080", "size isn't a setting, as settings' names are in capitals (CAST_HWENC): remove the line"},
		{"export kind=lg", "kind isn't a setting, as settings' names are in capitals (CAST_HWENC): remove the line"},
		{"BEAM_tv=x", ""},
	} {
		values := map[string]string{}
		lines := strings.Split(c.lines, "\n")
		why := ""
		for _, l := range lines {
			if why = plainWhy(l, values); why != "" {
				break
			}
		}
		want := c.why
		if want != "" && want != notALine && want != aBOM {
			want = notRun + ": " + want
		}
		if why != want {
			t.Errorf("%q:\n got %q\nwant %q", c.lines, why, want)
		}
	}
}

// The line suggested is itself plain, with the value meant
func TestPlainFormIsPlain(t *testing.T) {
	for _, v := range []string{"box", "dlna 127.0.0.9", "/home/me/My Films", `say "hi"`, "it's", `C:\x`, "a$b", "#x", ""} {
		form, ok := plainForm(v)
		if !ok {
			t.Errorf("%q: no plain form", v)
			continue
		}
		values := map[string]string{}
		if why := plainWhy("A="+form, values); why != "" || values["A"] != v {
			t.Errorf("%q: A=%s is %q, %q", v, form, why, values["A"])
		}
	}
	if _, ok := plainForm(`it's "$5"`); ok {
		t.Error(`it's "$5": a plain form`)
	}
}

// Reading the settings (linesAsRead) and changing them (textLines) see the same lines: a
// lone \r ends one as \n and \r\n do, and only the file's last line end makes no line.
func TestTextLinesAreTheLinesAsRead(t *testing.T) {
	for text, want := range map[string][]string{
		"a\rb\r":     {"a", "b", ""},
		"\r\n\r\n":   {"", "", ""},
		"\n":         {"", ""},
		"a\r\nb\n":   {"a", "b", ""},
		"a\n\rb":     {"a", "", "b"},
		"no end\r\n": {"no end", ""},
	} {
		read := linesAsRead(text)
		if !slices.Equal(read, want) {
			t.Errorf("linesAsRead(%q) = %q, want %q", text, read, want)
		}
		var changed []string
		for i, l := range textLines(text) {
			if l.was != i {
				t.Errorf("textLines(%q): line %d says it was %d", text, i, l.was)
			}
			changed = append(changed, l.text)
		}
		if read[len(read)-1] == "" {
			read = read[:len(read)-1]
		}
		if !slices.Equal(changed, read) {
			t.Errorf("textLines(%q) = %q, but the lines as read are %q", text, changed, read)
		}
	}
}
