package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// endless is a writer that never stops and never ends its line.
type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	e.read += len(p)
	return len(p), nil
}

// held gives its text, then fails the test if it's read again: a pipe left open would hang.
type held struct {
	t    *testing.T
	text string
}

func (h *held) Read(p []byte) (int, error) {
	if h.text == "" {
		h.t.Error("read on after the line")
		return 0, io.EOF
	}
	n := copy(p, h.text)
	h.text = h.text[n:]
	return n, nil
}

func TestFirstLine(t *testing.T) {
	for _, c := range []struct {
		in, line string
		ok       bool
	}{
		{"one\ntwo\n", "one", true}, {"no end", "no end", true}, {"\n", "", true}, {"", "", false},
		{"télé\xff\n", "télé�", true},
	} {
		if line, ok := firstLine(strings.NewReader(c.in)); line != c.line || ok != c.ok {
			t.Errorf("firstLine(%q) = %q %v", c.in, line, ok)
		}
	}
	e := &endless{}
	if line, ok := firstLine(e); len(line) != logLineMax || !ok || e.read > 2*logLineMax {
		t.Errorf("an endless line: kept %d, read %d", len(line), e.read)
	}
	if line, _ := firstLine(&held{t, "a line\n"}); line != "a line" {
		t.Errorf("a line from a pipe still open: %q", line)
	}
	if line, _ := firstLine(&held{t, strings.Repeat("é", logLineMax)}); line != strings.Repeat("é", logLineMax) {
		t.Errorf("as many characters as it takes: kept %d bytes", len(line))
	}
}

func TestParseLogs(t *testing.T) {
	max := int(^uint(0) >> 1)
	for _, c := range []struct {
		args string
		want logsArgs
		ok   bool
	}{
		{"", logsArgs{n: 50}, true},
		{"-f -n 3 -c cast -l INFO", logsArgs{n: 3, follow: true, part: "cast", level: "INFO"}, true},
		{"--follow -n07 --component=web --level=", logsArgs{n: 7, follow: true, part: "web"}, true},
		{"-n 99999999999999999999", logsArgs{n: max}, true},
		{"--bundle", logsArgs{n: 50, bundle: true}, true},
		{"--bundle f --keep-ips", logsArgs{n: 50, bundle: true, out: "f", keepIPs: true}, true},
		{"--bundle --keep-ips", logsArgs{n: 50, bundle: true, keepIPs: true}, true},
		{"-n 1 --path nonsense", logsArgs{n: 1, now: "--path"}, true},
		{"--debug-on", logsArgs{n: 50, now: "--debug-on"}, true},
		{"-h", logsArgs{n: 50, now: "--help"}, true},
		{"-n -3", logsArgs{}, false}, {"-n +3", logsArgs{}, false}, {"-n", logsArgs{}, false},
		{"-c", logsArgs{}, false}, {"-l", logsArgs{}, false}, {"--nope", logsArgs{}, false},
		{"--bundle f g", logsArgs{}, false},
	} {
		got, ok := parseLogs(strings.Fields(c.args))
		if ok != c.ok || ok && !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseLogs(%q) = %+v %v", c.args, got, ok)
		}
	}
	if a, ok := parseLogs([]string{"--bundle", ""}); ok {
		t.Errorf("an empty file name was taken: %+v", a)
	}
}

func TestLastLines(t *testing.T) {
	a := regexp.MustCompile("^a")
	for _, c := range []struct {
		text string
		n    int
		want string
	}{
		{"a1\nb1\na2\na3\n", 2, "a2\na3\n"}, {"a1\nb1\na2", 9, "a1\na2\n"}, {"a1\n", 0, ""}, {"", 5, ""}, {"b\n\n", 5, ""},
	} {
		if got := string(lastLines([]byte(c.text), a, c.n)); got != c.want {
			t.Errorf("lastLines(%q, %d) = %q", c.text, c.n, got)
		}
	}
}

func TestFollower(t *testing.T) {
	path := filepath.Join(t.TempDir(), "beam", "beam.log")
	var out bytes.Buffer
	w := &follower{path: path, wanted: regexp.MustCompile("^a"), out: &out}
	defer func() { // it made the folder: only its owner may look in
		if fi, err := os.Stat(filepath.Dir(path)); err != nil || fi.Mode().Perm() != 0o700 {
			t.Error(fi, err)
		}
	}()
	add := func(s string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
		if err == nil {
			_, err = f.WriteString(s)
		}
		if err == nil {
			err = f.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	shows := func(what, want string) {
		t.Helper()
		if err := w.more(); err != nil {
			t.Fatal(err)
		}
		if out.String() != want {
			t.Errorf("%s: %q, want %q", what, out.String(), want)
		}
		out.Reset()
	}
	if err := w.start(5); err != nil || out.Len() > 0 {
		t.Fatal(err, out.String())
	}
	defer func() { w.f.Close() }()
	shows("nothing new", "")
	add("a1\nb1\na2 ha")
	shows("half a line waits", "a1\n")
	add("lf\n")
	shows("for its end", "a2 half\n")
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	add("a3\n")
	shows("an emptied log, from its start", "a3\n")
	add("a4\n")
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	shows("moved, and no new one yet", "a4\n")
	f, err := os.OpenFile(path+".1", os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("a5\n") // a writer that had it open
	f.Close()
	add("a6\n")
	shows("the rest of the old one, then the new one", "a5\na6\n")
	add("a7\n")
	shows("and on", "a7\n")

	var last bytes.Buffer
	again := &follower{path: path, wanted: regexp.MustCompile(""), out: &last}
	add("cut sh")
	if err := again.start(1); err != nil || last.String() != "a7\n" {
		t.Errorf("start: %v %q", err, last.String())
	}
	again.out = failing{}
	add("ort\n")
	if err := again.more(); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("nobody reads it any more: %v", err)
	}
	again.f.Close()
}

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
