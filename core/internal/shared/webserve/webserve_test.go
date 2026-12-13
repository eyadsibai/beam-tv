package webserve

import "testing"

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
