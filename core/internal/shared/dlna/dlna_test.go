package dlna

import (
	"strings"
	"testing"
)

func TestParseTimeAndHMS(t *testing.T) {
	for in, want := range map[string]int64{"62": 62, "12.7": 12, "1:02:03": 3723, " 0:00:05 ": 5, "0:00:05.250": 5,
		"١٢": 12, "100:00:00": 360000} {
		if got, ok := ParseTime(in); !ok || got != want {
			t.Errorf("ParseTime(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "NOT_IMPLEMENTED", "1:2:3", "-5", " 62", "1:00", "1.", ".5"} {
		if got, ok := ParseTime(in); ok {
			t.Errorf("ParseTime(%q) = %d, want none", in, got)
		}
	}
	if got := HMS(3725); got != "1:02:05" {
		t.Errorf("HMS(3725) = %s", got)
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
func TestParseTimeNeverWraps(t *testing.T) {
	for _, in := range []string{"2562047788015216:00:00", "99999999999999999999:59:59"} {
		got, ok := ParseTime(in)
		if !ok || got < 0 || strings.HasPrefix(HMS(got), "-") {
			t.Errorf("ParseTime(%q) = %d %v (%s)", in, got, ok, HMS(got))
		}
	}
	if got, _ := ParseTime("2562047788015214:59:59"); got != 2562047788015214*3600+59*60+59 {
		t.Errorf("hours that fit are read as they are: %d", got)
	}
}

func TestCastSecondsAcceptsMinutesAndSeconds(t *testing.T) {
	for in, want := range map[string]int64{"0:30": 30, "125:05": 7505, " 1:23.7 ": 83, "99999999999999999999:59": 1<<63 - 1} {
		if got, ok := Seconds(in); !ok || got != want {
			t.Errorf("Seconds(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"1:0", "1:60", "1:05.", "-1:05"} {
		if _, ok := Seconds(in); ok {
			t.Errorf("Seconds(%q) accepted an invalid time", in)
		}
	}
}
