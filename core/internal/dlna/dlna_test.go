package dlna

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// The Range header is read as Python's http.server reads it, ISO-8859-1: a UTF-8 digit's
// bytes aren't digits there, so that header asks for the whole file.
func TestRangeHeaderIsLatin1(t *testing.T) {
	if kind, _, _ := parseByteRange(latin1("bytes=\u0663-"), 100); kind != "full" {
		t.Errorf("a UTF-8 digit in the Range header: %s, want full", kind)
	}
	if kind, start, end := parseByteRange(latin1("bytes=3-"), 100); kind != "partial" || start != 3 || end != 99 {
		t.Errorf("bytes=3-: %s %d %d", kind, start, end)
	}
	if got := latin1("a\xe9"); got != "a\u00e9" {
		t.Errorf("latin1 = %q", got)
	}
}

func TestParseByteRange(t *testing.T) {
	cases := []struct {
		header string
		size   int64
		kind   string
		start  int64
		end    int64
	}{
		{"", 100, "full", 0, 99}, {"bytes=0-9", 100, "partial", 0, 9}, {"bytes=90-", 100, "partial", 90, 99},
		{"bytes=-15", 100, "partial", 85, 99}, {"bytes=100-120", 100, "invalid", 0, -1},
		{"bytes=50-20", 100, "invalid", 0, -1}, {"bytes=0-10", 0, "invalid", 0, -1}, {"bytes=-", 100, "full", 0, 99},
		{"bytes=-0", 100, "invalid", 0, -1}, {"bytes=5-999999999999999999999", 100, "partial", 5, 99},
		{"bytes=١-٣", 100, "partial", 1, 3}, {"items=1-2", 100, "full", 0, 99},
	}
	for _, c := range cases {
		kind, start, end := parseByteRange(c.header, c.size)
		if kind != c.kind || start != c.start || end != c.end {
			t.Errorf("parseByteRange(%q, %d) = %s %d %d, want %s %d %d", c.header, c.size, kind, start, end, c.kind, c.start, c.end)
		}
	}
}

func TestSecsAndHMS(t *testing.T) {
	for in, want := range map[string]int64{"62": 62, "12.7": 12, "1:02:03": 3723, " 0:00:05 ": 5, "0:00:05.250": 5,
		"١٢": 12, "100:00:00": 360000} {
		if got, ok := secs(in); !ok || got != want {
			t.Errorf("secs(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "NOT_IMPLEMENTED", "1:2:3", "-5", " 62", "1:00", "1.", ".5"} {
		if got, ok := secs(in); ok {
			t.Errorf("secs(%q) = %d, want none", in, got)
		}
	}
	if got := hms(3725); got != "1:02:05" {
		t.Errorf("hms(3725) = %s", got)
	}
}

func TestLocation(t *testing.T) {
	for in, want := range map[string]string{
		"HTTP/1.1 200 OK\r\nLOCATION: http://a/d.xml\r\n\r\n": "http://a/d.xml",
		"HTTP/1.1 200 OK\r\nlocation:http://b/\r\n":           "http://b/",
		"HTTP/1.1 200 OK\r\nLocatİon: http://c/\r\n":          "http://c/",
		"HTTP/1.1 200 OK\r\nX-Location: http://no/\r\n":       "",
		"HTTP/1.1 200 OK\r\nlocation\x1a http://no/\r\n":      "",
		"HTTP/1.1 200 OK\r\nLocation:\r\n  http://next/\r\n":  "http://next/",
	} {
		got, _ := location(in)
		if got != want {
			t.Errorf("location(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBetween(t *testing.T) {
	s := "<c>a\nb</c><c>ok</c>"
	if got := between(s, "<c>", "</c>", true, false); len(got) != 1 || got[0] != "ok" {
		t.Errorf("between same line = %q", got)
	}
	if got := between(s, "<c>", "</c>", false, true); strings.Join(got, "|") != "a\nb|ok" {
		t.Errorf("between all = %q", got)
	}
}

// guessType must agree with Python's mimetypes on this machine (its table and the
// system's mime.types files).
func TestGuessTypeMatchesPython(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to compare with")
	}
	names := []string{"/v/a.mp4", "/v/a.MKV", "/v/a.mkv", "/v/a.avi", "/v/a.webm", "/v/a.mov", "/v/a.m4v", "/v/a.ts",
		"/v/a.mpg", "/v/a.wmv", "/v/a.flv", "/v/a.ogv", "/v/a.3gp", "/v/a.m2ts", "/v/a.mp4.gz", "/v/a.tgz",
		"/v/.hidden", "/v/noext", "/v/a.beamtest", "/v/a.srt", "/v/a.mp3", "/v/a.flac", "/v/a.jpg"}
	in, _ := json.Marshal(names)
	// beam-core carries Python 3.14's own table, and reads the files CPython's list names.
	// Older Pythons' tables differ a little, and some builds (Nix's) read other files.
	known, _ := json.Marshal(knownFiles)
	cmd := exec.Command(py, "-I", "-c", `import json, sys, mimetypes
if sys.version_info < (3, 14) or mimetypes.knownfiles != json.loads(sys.argv[1]):
    print("null")
    sys.exit()
print(json.dumps([mimetypes.guess_type(n)[0] or "" for n in json.load(sys.stdin)]))`, string(known))
	cmd.Stdin = strings.NewReader(string(in))
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	json.Unmarshal(out, &want)
	if want == nil {
		t.Skip("this python3 isn't 3.14 with its usual mime.types files, which beam-core follows")
	}
	for i, n := range names {
		if got := guessType(n); got != want[i] {
			t.Errorf("guessType(%q) = %q, python says %q", n, got, want[i])
		}
	}
}

func TestDIDLTruncatesLongTitles(t *testing.T) {
	title := strings.Repeat("é", 60) + ".mp4"
	got := truncateUTF8(title, 110)
	if want := strings.Repeat("é", 53) + "…"; got != want {
		t.Errorf("truncateUTF8 = %q, want %q", got, want)
	}
	if got := truncateUTF8("short", 110); got != "short" {
		t.Errorf("short title changed: %q", got)
	}
}

// An hour count too big for int64 seconds never wraps into a negative seek target.
func TestSecsNeverWraps(t *testing.T) {
	for _, in := range []string{"2562047788015216:00:00", "99999999999999999999:59:59"} {
		got, ok := secs(in)
		if !ok || got < 0 || strings.HasPrefix(hms(got), "-") {
			t.Errorf("secs(%q) = %d %v (%s)", in, got, ok, hms(got))
		}
	}
	if got, _ := secs("2562047788015214:59:59"); got != 2562047788015214*3600+59*60+59 {
		t.Errorf("hours that fit are read as they are: %d", got)
	}
}
